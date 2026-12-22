package llmgate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
)

func (c *Caller) callOnChannel(ctx context.Context, selection *SelectedChannel, prompt Prompt, trace *callLogContext) (result *CallResult, err error) {
	// 结束时统一释放选渠许可：健康结果恰好记账一次（成功 / 失败，
	// 取消按中性），随后幂等释放 in-flight 预留；未记账的探测名额按中性释放。
	// 与主链路 multi_channel_failover 的口径一致。
	defer func() {
		if selection == nil || selection.Permit == nil {
			return
		}
		var rateLimitErr *gateAttemptError
		rateLimited := errors.As(err, &rateLimitErr) && rateLimitErr.StatusCode == http.StatusTooManyRequests
		outcome := scheduler.ChannelHealthSuccess
		switch {
		case ctx.Err() != nil || upstreamcontrol.IsLocalError(err) || rateLimited:
			// 整体超时/取消：不计入渠道健康度（与主链路客户端取消口径一致）。
			outcome = scheduler.ChannelHealthNeutral
		case err != nil:
			outcome = scheduler.ChannelHealthFailure
		}
		selection.Permit.Finish(outcome)
		selection.Permit = nil
	}()
	upstream := selection.Upstream
	model, resolvable := resolveCallModel(prompt, upstream)
	if !resolvable {
		return nil, fmt.Errorf("内部调用渠道 %q 未能解析可用模型（请配置默认模型或模型映射）", upstream.Name)
	}
	// 模型已解析：清空映射，防止 Provider 再次重定向（与 visionlayer 同约定）。
	gateUpstream := upstream.Clone()
	gateUpstream.ClientIdentityMode = c.CfgManager.ClientIdentityModeFor(upstream)
	gateUpstream.DefaultModel = model
	gateUpstream.ModelMapping = nil
	if prompt.ReasoningEffort != "" {
		// 后台任务显式指定的强度不能被所选渠道的默认强度降档。
		gateUpstream.ReasoningEffort = prompt.ReasoningEffort
	}

	var body []byte
	var buildRequest func(context.Context, *config.UpstreamConfig, string, []byte) (*http.Request, error)
	var convertResponse func(*types.ProviderResponse) (*types.ClaudeResponse, error)
	if prompt.Protocol == "decisions" || prompt.Protocol == "systemone" {
		if selection.Kind != scheduler.ChannelKindDecisions {
			return nil, fmt.Errorf("决策调用必须使用 Decisions 渠道")
		}
		body, err = buildDecisionRequestBody(model, prompt)
		buildRequest = func(ctx context.Context, up *config.UpstreamConfig, key string, body []byte) (*http.Request, error) {
			return buildDecisionRequest(ctx, up, key, body, prompt.Protocol)
		}
		convertResponse = func(response *types.ProviderResponse) (*types.ClaudeResponse, error) {
			return decodeDecisionResponse(response.Body, prompt)
		}
	} else {
		provider := providers.GetProvider(upstream.ServiceType)
		if provider == nil {
			return nil, fmt.Errorf("内部调用渠道 %q 的服务类型 %q 不受支持", upstream.Name, upstream.ServiceType)
		}
		body, err = buildClaudeRequestBody(model, prompt)
		buildRequest = func(ctx context.Context, up *config.UpstreamConfig, key string, body []byte) (*http.Request, error) {
			return buildProviderRequest(ctx, provider, up, key, body)
		}
		convertResponse = provider.ConvertToClaudeResponse
	}
	if err != nil {
		return nil, err
	}

	urlResults := c.ChannelScheduler.GetSortedURLsForChannel(selection.Kind, selection.ChannelIndex, upstream.GetAllBaseURLs())
	var lastErr error
	failCount := 0

	for _, urlResult := range urlResults {
		baseURL := urlResult.URL
		keySelection := gateUpstream.ForBaseURL(baseURL)
		failedKeys := make(map[string]bool)
		for attempt := 0; attempt < len(upstream.APIKeys); attempt++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			apiKey, keyErr := c.CfgManager.GetNextAPIKey(&keySelection, failedKeys, "LlmGate")
			if keyErr != nil {
				lastErr = keyErr
				break
			}
			if c.ChannelScheduler.ShouldSuspendKey(baseURL, apiKey, selection.ChannelIndex, selection.Kind) {
				failedKeys[apiKey] = true
				continue
			}
			attemptStart := time.Now()
			attemptID := logger.NewRequestID()
			trace.sent, trace.stream, trace.firstTokenMs = false, false, 0
			upstreamCopy := keySelection.Clone()
			request, requestErr := buildRequest(ctx, upstreamCopy, apiKey, body)
			if requestErr != nil {
				requestErr = &gateAttemptError{Err: requestErr, message: redactCallText(requestErr.Error(), apiKey)}
				lastErr = requestErr
				failedKeys[apiKey] = true
				failCount++
				c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", 0, false, attemptStart, "build_request", requestErr.Error(), attempt > 0, nil)
				if failCount >= maxFailuresPerChannel {
					return nil, lastErr
				}
				continue
			}
			result, attemptErr := c.sendRequest(convertResponse, selection, upstreamCopy, trace, attemptID, model, baseURL, apiKey, request, attemptStart, attempt > 0)
			if attemptErr == nil {
				return result, nil
			}
			if trace.sent {
				trace.sentErr = attemptErr
			}
			lastErr = attemptErr
			if upstreamcontrol.IsLocalError(attemptErr) {
				return nil, attemptErr
			}
			failedKeys[apiKey] = true
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if !isRetryable(attemptErr) {
				return nil, attemptErr
			}
			failCount++
			if failCount >= maxFailuresPerChannel {
				return nil, lastErr
			}
			var responseErr *gateAttemptError
			if errors.As(attemptErr, &responseErr) && responseErr.StatusCode == 0 {
				// 网络或响应读取失败与 Key 无关，直接推进到下一个 URL。
				break
			}
		}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("内部调用渠道 %q 没有可用的 BaseURL", upstream.Name)
	}
	return nil, lastErr
}

// gateAttemptError 标记可重试的上游失败（与 visionlayer 的两层判定同构：
// 响应体谓词一票否决，再叠加状态码分类）。
type gateAttemptError struct {
	StatusCode int
	Err        error
	message    string
	kind       upstreamreq.ResponseErrorKind
	noRetry    bool // 仅由原始 error.code 否决当前渠道内的重试，范围窄于全局换模判据。
}

func (e *gateAttemptError) Error() string {
	if e.message != "" {
		return e.message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("内部调用上游返回 HTTP %d", e.StatusCode)
}

func (e *gateAttemptError) Unwrap() error { return e.Err }

func isRetryable(err error) bool {
	var gateErr *gateAttemptError
	if !errors.As(err, &gateErr) || gateErr == nil {
		// 网络错误等非上游响应失败：值得换 Key/URL 重试。
		return true
	}
	if gateErr.StatusCode == 0 {
		return true
	}
	if gateErr.noRetry {
		return false
	}
	retryable, _ := upstreamreq.ClassifyUpstreamStatus(gateErr.StatusCode)
	return retryable
}

// sendRequest 发送一次上游请求并解析响应。超时与取消由 request 自带的
// context（调用方注入）控制。
func (c *Caller) sendRequest(
	convertResponse func(*types.ProviderResponse) (*types.ClaudeResponse, error),
	selection *SelectedChannel,
	upstream *config.UpstreamConfig,
	trace *callLogContext,
	attemptID, model, baseURL, apiKey string,
	request *http.Request,
	attemptStart time.Time,
	retried bool,
) (*CallResult, error) {
	timeout := c.timeoutDuration()
	if c.EnvConfig != nil && c.EnvConfig.Current().EnableRequestLogs && trace.APIType != "cmd_gate" && trace.APIType != "ai_search" {
		body, readErr := io.ReadAll(request.Body)
		_ = request.Body.Close()
		if readErr != nil {
			c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", 0, false, attemptStart, "request_body", readErr.Error(), retried, nil)
			return nil, fmt.Errorf("读取内部调用请求体失败: %w", readErr)
		}
		request.Body = io.NopCloser(bytes.NewReader(body))
		logger.RecordTraffic(logger.TrafficLog{
			RequestID:   trace.RequestID,
			AttemptID:   attemptID,
			Phase:       logger.PhaseUpstreamRequest,
			APIType:     trace.APIType,
			Method:      request.Method,
			URL:         request.URL.String(),
			HeadersJSON: logger.MaskedHeaderJSON(request.Header),
			Body:        string(body),
		})
	}
	c.ChannelScheduler.RecordRequestStart(baseURL, apiKey, selection.ChannelIndex, selection.Kind)
	metricsRequestID := c.ChannelScheduler.RecordRequestConnected(baseURL, apiKey, model, selection.ChannelIndex, selection.Kind)
	request = request.WithContext(logger.ContextWithAttemptID(logger.ContextWithRequestID(request.Context(), trace.RequestID), attemptID))
	request = request.WithContext(httpclient.WithSendObserver(request.Context(), func() { trace.sent = true }))
	response, requestErr := httpclient.SendForUpstream(request, timeout, c.CfgManager, upstream, apiKey)
	if requestErr != nil && upstreamcontrol.IsLocalError(requestErr) {
		c.recordFinalizeNeutral(baseURL, apiKey, selection, metricsRequestID)
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", http.StatusServiceUnavailable, false, attemptStart, httpclient.SendErrorType(requestErr), requestErr.Error(), retried, nil)
		return nil, requestErr
	}
	var streamed *types.ClaudeResponse
	var body []byte
	statusCode := 0
	if requestErr == nil {
		defer response.Body.Close()
		statusCode = response.StatusCode
		if statusCode >= 200 && statusCode < 300 && sse.IsEventStreamContentType(response.Header.Get("Content-Type")) {
			trace.stream = true
			streamed, requestErr = collectStream(request.Context(), response, upstream.ServiceType, trace, attemptStart)
			if requestErr == nil {
				body, requestErr = codec.MarshalJSONNoEscape(streamed)
			}
		} else {
			body, requestErr = readBoundedResponse(response)
		}
		_ = response.Body.Close()
		if requestErr == nil && c.EnvConfig != nil && c.EnvConfig.Current().EnableResponseLogs && trace.APIType != "cmd_gate" && trace.APIType != "ai_search" {
			logger.RecordTraffic(logger.TrafficLog{
				RequestID:   trace.RequestID,
				AttemptID:   attemptID,
				Phase:       logger.PhaseUpstreamResponse,
				APIType:     trace.APIType,
				StatusCode:  statusCode,
				HeadersJSON: logger.MaskedHeaderJSON(response.Header),
				Body:        string(body),
			})
		}
	}
	if requestErr != nil {
		if ctxErr := request.Context().Err(); ctxErr != nil {
			c.recordFinalizeNeutral(baseURL, apiKey, selection, metricsRequestID)
			status, reason := httpclient.ContextFailure(ctxErr, statusCode)
			c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, status, statusCode, false, attemptStart, reason, ctxErr.Error(), retried, nil)
			return nil, ctxErr
		}
		c.recordFinalizeFailure(baseURL, apiKey, selection, metricsRequestID)
		if !errors.Is(requestErr, httpclient.ErrClientSetup) && !upstreamreq.IsResponseRejection(requestErr) {
			c.ChannelScheduler.MarkURLFailure(selection.Kind, selection.ChannelIndex, baseURL)
		}
		var errorType string
		if response == nil {
			errorType = httpclient.SendErrorType(requestErr)
		} else {
			errorType = httpclient.BodyErrorType(requestErr, "read_response")
		}
		err := &gateAttemptError{Err: requestErr, message: redactCallText(requestErr.Error(), apiKey)}
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", statusCode, false, attemptStart, errorType, requestErr.Error(), retried, nil)
		return nil, err
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		failure := upstreamreq.ClassifyResponseFailure(response.StatusCode, body)
		if response.StatusCode == http.StatusTooManyRequests {
			c.recordFinalizeNeutral(baseURL, apiKey, selection, metricsRequestID)
		} else {
			c.recordFinalizeFailure(baseURL, apiKey, selection, metricsRequestID)
			if failure.EndpointFailure {
				c.ChannelScheduler.MarkURLFailure(selection.Kind, selection.ChannelIndex, baseURL)
			}
		}
		err := &gateAttemptError{
			StatusCode: response.StatusCode,
			kind:       failure.Kind,
			noRetry:    upstreamreq.IsNonRetryableUpstreamErrorBody(body),
			Err: fmt.Errorf("内部调用渠道 %q 返回 HTTP %d（协议=%s，模型=%s，URL=%s）: %s",
				upstream.Name, response.StatusCode, upstream.ServiceType, model, baseURL, truncateBody([]byte(redactCallText(string(body), apiKey)))),
		}
		err.message = redactCallText(err.Err.Error(), apiKey)
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", response.StatusCode, false, attemptStart, failure.Reason, string(body), retried, nil)
		return nil, err
	}
	claudeResponse := streamed
	var convertErr error
	if claudeResponse == nil {
		claudeResponse, convertErr = convertResponse(&types.ProviderResponse{StatusCode: response.StatusCode, Headers: response.Header, Body: body})
	}
	if convertErr != nil {
		c.recordFinalizeFailure(baseURL, apiKey, selection, metricsRequestID)
		var errorType string
		var endpointFailure bool
		if upstreamreq.IsUpstreamErrorEnvelope(body) {
			failure := upstreamreq.ClassifyResponseFailure(response.StatusCode, body)
			errorType, endpointFailure = failure.Reason, failure.EndpointFailure
		} else {
			errorType = httpclient.BodyErrorType(convertErr, "response_conversion")
			endpointFailure = !upstreamreq.IsResponseRejection(convertErr)
		}
		if endpointFailure {
			c.ChannelScheduler.MarkURLFailure(selection.Kind, selection.ChannelIndex, baseURL)
		}
		err := fmt.Errorf("解析内部调用响应失败: %w", convertErr)
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", response.StatusCode, false, attemptStart, errorType, err.Error(), retried, nil)
		return nil, &gateAttemptError{Err: err, message: redactCallText(err.Error(), apiKey)}
	}
	result := types.ClaudeResponseText(claudeResponse)
	if result == "" {
		c.recordFinalizeFailure(baseURL, apiKey, selection, metricsRequestID)
		err := fmt.Errorf("内部调用渠道 %q 未返回文字结果", upstream.Name)
		// Claude 原生透传可能把 2xx 错误信封解为零值消息，不能把明确的拒绝记成空回复。
		reason := "empty_response"
		if upstreamreq.IsUpstreamErrorEnvelope(body) {
			reason = upstreamreq.ResponseErrorType(response.StatusCode, body)
		}
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", response.StatusCode, false, attemptStart, reason, err.Error(), retried, nil)
		return nil, err
	}
	c.ChannelScheduler.RecordRequestFinalizeSuccess(baseURL, apiKey, selection.ChannelIndex, metricsRequestID, claudeResponse.Usage, selection.Kind)
	c.ChannelScheduler.RecordRequestEnd(baseURL, apiKey, selection.ChannelIndex, selection.Kind)
	c.ChannelScheduler.MarkURLSuccess(selection.Kind, selection.ChannelIndex, baseURL)
	c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "completed", response.StatusCode, true, attemptStart, "", "", retried, claudeResponse.Usage)
	return &CallResult{Text: result, StopReason: claudeResponse.StopReason, Usage: claudeResponse.Usage, RequestID: trace.RequestID, Model: model, ChannelName: upstream.Name}, nil
}

func readBoundedResponse(response *http.Response) ([]byte, error) {
	read := func(reader io.Reader) ([]byte, error) {
		body, err := utils.ReadAllWithLimit(reader, -1, maxResponseBodyBytes)
		if err != nil {
			return nil, fmt.Errorf("读取内部调用响应失败: %w", err)
		}
		if len(body) > maxResponseBodyBytes {
			return nil, fmt.Errorf("%w：内部调用响应超过 %d 字节上限", codec.ErrResponseLimit, maxResponseBodyBytes)
		}
		return body, nil
	}
	body, err := read(response.Body)
	if err != nil {
		return nil, err
	}
	encoding := codec.ContentEncodingWithGzipSniff(response.Header, body)
	if encoding == "" {
		return body, nil
	}
	decoded, _, err := codec.DecompressBodyWithLimit(encoding, body, maxResponseBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("解压内部调用响应失败: %w", err)
	}
	return decoded, nil
}

// buildProviderRequest 以显式输入构造上游请求：
// providers 统一以 Claude Messages 请求体为输入（visionlayer 同此约定），
// 经 RequestInput 显式传入 context / method / header / body，
// 不再伪造 gin 测试上下文；也绝不携带管理端 cookie / x-proxy-key。
func buildProviderRequest(ctx context.Context, provider providers.Provider, upstream *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
	outcome, err := providers.BuildUpstreamRequest(provider, providers.RequestInput{
		Ctx:    ctx,
		Method: http.MethodPost,
		Path:   "/v1/messages",
		Header: http.Header{"Content-Type": []string{"application/json"}},
		Body:   body,
	}, upstream, apiKey)
	if err != nil {
		return nil, err
	}
	if outcome.Request == nil || outcome.Request.Body == nil {
		return nil, fmt.Errorf("内部调用渠道 %q 转换后缺少请求体", upstream.Name)
	}
	if err := ctx.Err(); err != nil {
		_ = outcome.Request.Body.Close()
		return nil, err
	}
	return outcome.Request, nil
}

func buildClaudeRequestBody(model string, prompt Prompt) ([]byte, error) {
	maxTokens := prompt.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultMaxTokens
	}
	request := map[string]any{
		"model":      model,
		"max_tokens": maxTokens,
		"stream":     prompt.Stream,
	}
	if prompt.ReasoningEffort != "" {
		request["output_config"] = map[string]any{"effort": prompt.ReasoningEffort}
	}
	if system := strings.TrimSpace(prompt.System); system != "" {
		request["system"] = system
	}
	messages := make([]any, 0, len(prompt.Messages))
	for _, message := range prompt.Messages {
		messages = append(messages, map[string]any{
			"role":    message.Role,
			"content": message.Content,
		})
	}
	request["messages"] = messages
	return codec.MarshalJSONNoEscape(request)
}
