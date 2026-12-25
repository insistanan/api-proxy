// 模型映射显式目标渠道分支、响应读取与单次候选响应交付收尾。
// 目标渠道以替换后的单一映射单跳执行；响应交付负责关闭响应体、记录观测与返回健康结果。

package proxycore

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
)

// bindModelTarget 只接收当前尝试持有的可写副本，禁止再次解析目标渠道自身的映射。
func bindModelTarget(up *config.UpstreamConfig, requested, model string) {
	// 空模型只有通配规则能命中，不能将它绑定到空键。
	requested = strings.TrimSpace(requested)
	if requested == "" {
		requested = "*"
	}
	up.DefaultModel = ""
	up.ModelMapping = map[string][]string{requested: {model}}
	up.ModelMappingOrder = nil
	up.ModelMappingChannels = nil
}

// tryMappedChannelTarget 把一个"目标模型 + 显式目标渠道"交给目标渠道执行。
// 返回的 error 仅表示目标渠道在发送前不可用（不存在、禁用、无密钥、熔断、自指等），
// 此时未向上游发送任何请求；调用方据 Fuzzy 模式决定转入下一候选还是直接报错。
// 目标渠道已发送请求后的结果放在 UpstreamAttemptResult 中返回，其 Health 为目标渠道自身的结论，
// 调用方不得把它当作源渠道的健康结果。
func (a UpstreamAttempt) tryMappedChannelTarget(target config.UpstreamModelTarget) (UpstreamAttemptResult, error) {
	if target.ChannelID == a.Upstream.ID {
		return UpstreamAttemptResult{}, fmt.Errorf("映射目标渠道不能是本渠道自身")
	}

	selection, err := a.ChannelScheduler.SelectMappedChannel(a.Kind, target.ChannelID)
	if err != nil {
		return UpstreamAttemptResult{}, err
	}
	permit := selection.Permit
	defer permit.Release()
	targetIdx := selection.ChannelIndex
	targetCopy := selection.Upstream
	if targetCopy.BuiltinProvider != "" || a.Upstream.BuiltinProvider != "" {
		return UpstreamAttemptResult{}, fmt.Errorf("内置免费渠道不支持跨渠道模型映射，请使用 free/ 模型直接请求")
	}

	baseURLs := targetCopy.GetAllBaseURLs()
	if len(baseURLs) == 0 {
		return UpstreamAttemptResult{}, fmt.Errorf("映射目标渠道 %q 没有可用 BaseURL", targetCopy.Name)
	}

	bindModelTarget(targetCopy, a.RequestedModel, target.Model)

	mapped := a
	mapped.Upstream = targetCopy
	mapped.URLResults = a.ChannelScheduler.GetSortedURLsForChannel(a.Kind, targetIdx, baseURLs)
	mapped.LogContext.ChannelIndex = targetIdx

	// 闭包按目标渠道下标重新绑定：密钥降级与 URL 健康必须写到目标渠道，而不是源渠道。
	if a.DeprioritizeKey != nil {
		mapped.DeprioritizeKey = keyDeprioritizer(a.ConfigManager, a.Kind, targetIdx, a.APIType)
	}
	if a.MarkURLFailure != nil {
		mapped.MarkURLFailure = func(url string) {
			a.ChannelScheduler.MarkURLFailure(a.Kind, targetIdx, url)
		}
	}
	if a.MarkURLSuccess != nil {
		mapped.MarkURLSuccess = func(url string) {
			a.ChannelScheduler.MarkURLSuccess(a.Kind, targetIdx, url)
		}
	}

	log.Printf("[%s-ModelMapping] 模型 %s 指定目标渠道 [%d] %s，目标模型 %s",
		a.APIType, a.RequestedModel, targetIdx, targetCopy.Name, target.Model)

	result := mapped.tryWithAllKeys()
	// 目标渠道的健康结论只提交给目标许可。
	recordChannelHealth(a.ChannelScheduler, a.Kind, targetIdx, result.Health, result.Attempted, a.APIType, permit)
	return result, nil
}

type attemptStatus string

const (
	attemptCompleted attemptStatus = "completed"
	attemptFailed    attemptStatus = "failed"
	attemptCancelled attemptStatus = "cancelled"
	attemptBlocked   attemptStatus = "blocked"
)

type attemptResult struct {
	status       attemptStatus
	statusCode   int
	errorType    string
	errorMessage string
	retried      bool
	usage        *types.Usage
}

func (a UpstreamAttempt) finish(baseURL, apiKey, requestID string, start time.Time, result attemptResult) {
	c := a.Context
	observation := currentAvailabilityObservation(c)
	if observation != nil {
		if observation.recorded {
			return
		}
		observation.recorded = true
		start = observation.startedAt
		if logger.AttemptIDFromContext(c.Request.Context()) != observation.attemptID {
			c.Request = c.Request.WithContext(logger.ContextWithAttemptID(c.Request.Context(), observation.attemptID))
		}
	}
	if state := requestLifecycle(c); state != nil {
		state.Status = string(result.status)
		state.StatusCode = result.statusCode
		state.ErrorType = result.errorType
		state.ErrorMessage = truncateLogMessage(result.errorMessage, 500)
	}
	finishedAt := time.Now()
	attemptID := ""
	if observation != nil {
		attemptID = observation.attemptID
	}
	if attemptID == "" && c != nil && c.Request != nil {
		attemptID = logger.AttemptIDFromContext(c.Request.Context())
	}
	if attemptID == "" {
		attemptID = nextAttemptLogID("attempt")
	}
	success := result.status == attemptCompleted
	currentCacheKeepalive(c).Result(attemptID, success, result.usage)
	// 账本与日志共用同一份输入口径，异常只记录一次。
	tokens := attemptTokens(attemptID, result.usage)
	recordAttemptUsage(c, observation, attemptID, finishedAt, result.usage, tokens)
	if a.LogContext.LogStore == nil && a.LogContext.RequestLogStore == nil {
		return
	}
	a.recordAttemptLog(requestID, baseURL, apiKey, attemptID, start, finishedAt, result, tokens)
}

// candidateAttempt 绑定单次候选：兼容重试和响应交付共享同一记账身份。
// 重试与跨 URL 状态通过指针共享，只在当前请求内使用。
type candidateAttempt struct {
	attempt          UpstreamAttempt
	baseURL          string
	apiKey           string
	originalURLIndex int
	startedAt        time.Time
	requestLogID     string
	upstream         *config.UpstreamConfig
	lifecycle        *attemptLifecycle
	failover         *upstreamFailoverState
	retries          *candidateRetryState
}

func (step candidateAttempt) finish(result attemptResult) {
	step.attempt.finish(step.baseURL, step.apiKey, step.requestLogID, step.startedAt, result)
}

// failAddress 在交付前放弃当前地址，保留底层错误供调度判断。
func (step candidateAttempt) failAddress(err error) candidateOutcome {
	step.failover.lastError = err
	step.failover.lastFailoverError = upstreamNetworkFailure(err)
	step.recordAddressFailure()
	return candidateBreakURL()
}

func (step candidateAttempt) recordAddressFailure() {
	step.lifecycle.finalizeTransportFailure()
	if step.attempt.MarkURLFailure != nil {
		step.attempt.MarkURLFailure(step.baseURL)
	}
}

// consumeResponse 在判定重试前释放响应。流模式适配可能替换 Body，关闭时读取最终值。
func (step *candidateAttempt) consumeResponse(resp *http.Response) (*types.Usage, time.Time, error) {
	a := &step.attempt
	defer a.closeBody(resp)
	c := a.Context
	var usage *types.Usage
	startedDelivery := time.Now()
	isSSE := sse.IsEventStreamContentType(resp.Header.Get("Content-Type"))
	a.observeResponseModel(resp)
	err := adaptUpstreamStreamMode(c.Request.Context(), resp, step.upstream, a.IsStream, a.EnvConfig.Current().MaxRequestBodySize)
	if err == nil {
		usage, err = a.HandleSuccess(c, resp, step.upstream, step.apiKey)
	}
	deliveredAt := time.Now()
	if isSSE {
		log.Printf("[%s-SSE] attemptId=%s 流处理耗时=%s 成功=%t", a.APIType, logger.AttemptIDFromContext(c.Request.Context()),
			deliveredAt.Sub(startedDelivery).Round(time.Millisecond), err == nil)
	}
	return usage, deliveredAt, err
}

// deliverResponse 完成本候选收尾，并区分切换地址、重选 Key 和停止交付。
func (step candidateAttempt) deliverResponse(resp *http.Response) candidateOutcome {
	a := step.attempt
	c := a.Context
	channelScheduler := a.ChannelScheduler
	logCtx := a.LogContext
	currentBaseURL := step.baseURL
	originalIdx := step.originalURLIndex
	apiKey := step.apiKey
	upstreamCopy := step.upstream
	lifecycle := step.lifecycle

	usage, deliveredAt, err := step.consumeResponse(resp)
	// HandleSuccess 成功返回代表协议响应已交付。客户端随后结束 SSE 或
	// 关闭连接，不应覆盖本轮成功；交付前的取消仍由响应处理器返回错误。
	// 失败通知也可能触发取消；已写出的流应保留原始故障或明确的下游写错。
	if cancelErr := c.Request.Context().Err(); err != nil && cancelErr != nil {
		result := attemptResult{status: attemptCancelled, statusCode: resp.StatusCode, errorType: "client_cancelled", errorMessage: cancelErr.Error(), usage: usage}
		if types.IsDownstreamWriteError(err) || (c.Writer.Written() && hasStreamFailure(err)) {
			result.errorType, result.errorMessage = responseFailureType(err), err.Error()
			cancelErr = err
			if !isClientSideError(err) {
				result.status, result.statusCode = attemptFailed, upstreamNetworkFailure(err).Status
			}
		}
		if result.status == attemptFailed {
			lifecycle.finalizeNeutral()
		} else {
			lifecycle.finalizeClientCancelled()
		}
		step.finish(result)
		return candidateDone(UpstreamAttemptResult{Handled: true, Usage: usage, LastError: cancelErr, Health: channelHealthNeutral})
	}
	if err != nil {
		return step.deliveredResponseFailure(resp, err, usage)
	}

	if a.MarkURLSuccess != nil {
		a.MarkURLSuccess(currentBaseURL)
	}

	lifecycle.finalizeSuccessful(usage)
	step.finish(attemptResult{status: attemptCompleted, statusCode: resp.StatusCode, usage: usage})
	// 记录会话 BaseURL 粘滞，后续请求优先同 URL 以利 prompt cache
	if channelScheduler != nil && logCtx.ConversationID != "" {
		channelScheduler.SetPreferredBaseURL(logCtx.ConversationID, currentBaseURL)
		// 这里仍持有实际交付候选，外层可能只知道映射前的渠道。
		if registry := c.Services.Conversations; registry != nil {
			registry.MarkSuccess(logCtx.ConversationID, conversation.DeliveryTarget{
				Kind: string(a.Kind), ChannelID: upstreamCopy.ID, ChannelIndex: logCtx.ChannelIndex,
				ChannelName: upstreamCopy.Name, Model: config.ResolveUpstreamModel(a.RequestedModel, upstreamCopy),
				DeliveredAt: deliveredAt,
			})
		}
	}
	return candidateDone(UpstreamAttemptResult{
		Handled: true, SuccessKey: apiKey, SuccessBaseURLIdx: originalIdx,
		Usage: usage, Health: channelHealthSuccess,
	})
}

// deliveredResponseFailure 处理响应交付阶段的失败，并给出候选去留。
func (step candidateAttempt) deliveredResponseFailure(resp *http.Response, err error, usage *types.Usage) candidateOutcome {
	a := step.attempt
	c := a.Context
	cfgManager := a.ConfigManager
	apiType := a.APIType
	currentBaseURL := step.baseURL
	apiKey := step.apiKey
	upstreamCopy := step.upstream
	lifecycle := step.lifecycle
	failoverState := step.failover
	retryState := step.retries

	failoverState.lastError = err
	decision := classifyResponseProcessingError(err, c.Writer.Written())
	// 本渠道最终健康结果：除"响应已提交后的真实上游中断"按失败
	// 记账外，取消/内容安全/本地检查错误均为中性。
	health := channelHealthNeutral
	switch decision.action {
	case responseProcessingLocalFailure:
		lifecycle.finalizeNeutral()
		step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusInternalServerError, errorType: "local_response", errorMessage: err.Error(), usage: usage})
		if !c.Writer.Written() {
			c.WriteError(http.StatusInternalServerError, "LOCAL_RESPONSE_ERROR", err.Error())
		}
	case responseProcessingClientCancelled:
		// 客户端取消/断开：计入总请求数但不计入失败
		lifecycle.finalizeClientCancelled()
		step.finish(attemptResult{status: attemptCancelled, statusCode: resp.StatusCode, errorType: responseFailureType(err), errorMessage: err.Error(), usage: usage})
		log.Printf("[%s-Cancel] 请求已取消，停止渠道 failover", apiType)

	case responseProcessingContentSafety:
		lifecycle.finalizeNeutral()
		step.finish(attemptResult{status: attemptBlocked, statusCode: http.StatusForbidden, errorType: "content_safety", errorMessage: decision.safetyErr.Error(), usage: usage})
		if c.Writer.Written() {
			if writeErr := c.Writer.SafetyError(decision.safetyErr, true, false); writeErr != nil {
				log.Printf("[%s-ContentSafety] 流错误写出失败: %v", apiType, writeErr)
			}
		} else {
			if writeErr := c.Writer.SafetyError(decision.safetyErr, false, false); writeErr != nil {
				log.Printf("[%s-ContentSafety] 协议错误写出失败: %v", apiType, writeErr)
				c.WriteError(http.StatusInternalServerError, "CONTENT_SAFETY_RESPONSE_ERROR", writeErr.Error())
			}
		}

	case responseProcessingContentSafetyHook:
		lifecycle.finalizeNeutral()
		step.finish(attemptResult{status: attemptFailed, statusCode: http.StatusInternalServerError, errorType: "content_safety_hook", errorMessage: decision.hookErr.Error(), usage: usage})
		log.Printf("[%s-ContentSafety] 本地响应检查失败: %v", apiType, decision.hookErr)
		if c.Writer.Written() {
			if writeErr := c.Writer.SafetyError(decision.hookErr, true, true); writeErr != nil {
				log.Printf("[%s-ContentSafety] 流内部错误写出失败: %v", apiType, writeErr)
			}
		} else {
			c.WriteError(http.StatusInternalServerError, "CONTENT_SAFETY_HOOK_ERROR", "内容安全检查失败")
		}

	case responseProcessingRetryCandidate:
		lifecycle.finalizeNeutral()
		// 重试许可不等于模型满载，日志和可用性仍记录本次失败的原始原因。
		failoverState.markNeutralTermination()

		candidate := currentBaseURL + "\x00" + apiKey
		canRetry := retryState.CanRetryCandidate(candidate, c.Request.Context())
		step.finish(attemptResult{status: attemptFailed, statusCode: resp.StatusCode, errorType: responseFailureType(err), errorMessage: err.Error(), retried: canRetry, usage: usage})
		if canRetry {
			retryCount := retryState.RecordCandidateRetry(candidate)
			log.Printf("[%s-Retry] 上游未产出内容，使用同一 BaseURL 和 Key 重试 (%d/%d)", apiType, retryCount, defaultMaxSameCandidateRetries)
			return candidateRetry()
		}

		// 仅在本次请求内排除该 Key，继续其他候选；不写入 Key 熔断和失败率。
		retryState.MarkKeyFailed(apiKey)
		failoverState.lastFailoverError = &FailoverError{Status: http.StatusServiceUnavailable, Body: []byte(err.Error())}
		return candidateRetry()

	case responseProcessingChannelFailure:
		// 真实渠道故障：计入失败指标
		failureStatus := resp.StatusCode
		if failureStatus >= http.StatusOK && failureStatus < http.StatusMultipleChoices {
			failureStatus = http.StatusBadGateway
		}
		shouldRetryResponseProcessing := !c.Writer.Written()
		errorType := responseFailureType(err)
		if isTransportError(err) {
			failureStatus = upstreamNetworkFailure(err).Status
			step.finish(attemptResult{status: attemptFailed, statusCode: failureStatus, errorType: errorType, errorMessage: err.Error(), retried: shouldRetryResponseProcessing, usage: usage})
			log.Printf("[%s-BaseURL] 上游响应读取中断 attemptId=%s: %s", apiType, logger.AttemptIDFromContext(c.Request.Context()), truncateLogMessage(err.Error(), utils.ErrorPayloadLimit))
			if shouldRetryResponseProcessing {
				return step.failAddress(err)
			}
			step.recordAddressFailure()
			return candidateDone(UpstreamAttemptResult{Handled: true, Usage: usage, LastError: err, Health: channelHealthFailure})
		}
		cfgManager.MarkKeyAsFailed(upstreamCopy, apiKey, apiType)
		lifecycle.finalizeFailed()
		step.finish(attemptResult{status: attemptFailed, statusCode: failureStatus, errorType: errorType, errorMessage: err.Error(), retried: shouldRetryResponseProcessing, usage: usage})
		log.Printf("[%s-Key] 警告: 响应处理失败: %s", apiType, truncateLogMessage(err.Error(), utils.ErrorPayloadLimit))
		if shouldRetryResponseProcessing {
			retryState.MarkKeyFailed(apiKey)
			if a.MarkURLFailure != nil && !upstreamreq.IsResponseRejection(err) {
				a.MarkURLFailure(currentBaseURL)
			}
			failoverState.lastFailoverError = &FailoverError{
				Status: failureStatus,
				Body:   []byte(err.Error()),
			}
			return candidateRetry()
		}
		// 响应已提交后的真实上游中断：渠道按失败记账，但不再故障转移。
		health = channelHealthFailure
	}
	return candidateDone(UpstreamAttemptResult{Handled: true, Usage: usage, LastError: err, Health: health})
}

// maxEnvelopeSniffBytes 是 2xx 错误信封检测的最大读取字节数。错误信封必然
// 很小；正常非流式响应通常也在该上限内（HandleSuccess 本就全量读）；超过
// 上限的巨型响应按读失败处理，走 failover 让其他候选接手。
const maxEnvelopeSniffBytes = 10 * 1024 * 1024

// Images 成功响应可能包含很大的 base64 JSON；只缓冲足以识别常见错误信封的前缀。
const maxImagesEnvelopeSniffBytes = 64 * 1024

// prefixReadCloser 回放已读取的前缀，同时保留原响应体的关闭责任。
type prefixReadCloser struct {
	io.Reader
	io.Closer
}

// readBodyWithLimit 读取响应体，超过 limit 返回错误（与静默截断相比，
// 显式失败能触发 failover 而不是把半个 JSON 交给下游解析）。
func readBodyWithLimit(body io.Reader, contentLength, limit int64) ([]byte, error) {
	limited, err := utils.ReadAllWithLimit(body, contentLength, limit)
	if err != nil {
		return nil, fmt.Errorf("读取上游响应体失败: %w", err)
	}
	if int64(len(limited)) > limit {
		return nil, fmt.Errorf("%w（%d MB）", codec.ErrResponseLimit, limit/1024/1024)
	}
	return limited, nil
}

// 同候选重建后必须同时替换正文和判据，避免沿用上一次拒绝的原因。
type upstreamRejection struct {
	body    []byte
	failure upstreamreq.ResponseFailure
}

// readUpstreamErrorBody 对线上读取和解压后的错误正文应用同一上限。
// 超限或读取失败立即关闭响应，不排空异常正文，也不把截断内容用于错误分类。
func readUpstreamErrorBody(resp *http.Response) (upstreamRejection, error) {
	defer resp.Body.Close()
	body, err := readBodyWithLimit(resp.Body, resp.ContentLength, maxEnvelopeSniffBytes)
	if err != nil {
		return upstreamRejection{}, err
	}
	body, _, err = codec.DecompressBodyWithLimit(codec.GetContentEncoding(resp.Header), body, maxEnvelopeSniffBytes)
	if err != nil {
		return upstreamRejection{}, fmt.Errorf("解压上游错误响应体失败: %w", err)
	}
	failure := upstreamreq.ClassifyResponseFailure(resp.StatusCode, body)
	if resp.StatusCode == http.StatusTooManyRequests {
		if err := httpclient.FinishRateLimit(resp, failure.ModelCapacity); err != nil {
			// 正文已完整读完并解压、限流也已结算释放，保留 429 分类与正文，与其余状态码的 defer Close 对称。
			log.Printf("[Upstream-RateLimit] 警告: 关闭已读取的 429 响应体失败: %v", err)
		}
	}
	return upstreamRejection{body: body, failure: failure}, nil
}

// readImagesErrorEnvelopePrefix 只缓冲有限前缀。超过预算时立即恢复完整响应流，
// 让 Images 适配器继续处理大块 base64，而不在共享错误信封检查阶段整包缓存。
func readImagesErrorEnvelopePrefix(resp *http.Response) ([]byte, bool, error) {
	prefix, err := utils.ReadAllWithLimit(resp.Body, -1, maxImagesEnvelopeSniffBytes)
	// 最后一批数据可能同时带有连接错误，不能被前缀长度判断覆盖。
	if err != nil {
		return nil, false, fmt.Errorf("读取 Images 上游错误信封失败: %w", err)
	}
	if int64(len(prefix)) > maxImagesEnvelopeSniffBytes {
		resp.Body = &prefixReadCloser{Reader: io.MultiReader(bytes.NewReader(prefix), resp.Body), Closer: resp.Body}
		return nil, false, nil
	}
	return prefix, true, nil
}

// looksLikeJSONResponse 判断上游响应是否声称 JSON 载荷。错误信封只可能是
// JSON；SSE / 图片 / 其他二进制响应直接跳过检测。
func looksLikeJSONResponse(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		return true // 无 Content-Type 时保守检测（body 谓词本身会做 JSON 校验）
	}
	mediaType := contentType
	if idx := strings.Index(contentType, ";"); idx >= 0 {
		mediaType = contentType[:idx]
	}
	mediaType = strings.TrimSpace(strings.ToLower(mediaType))
	return mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")
}
