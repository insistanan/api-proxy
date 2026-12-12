package llmgate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/sensitive"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

const (
	// DefaultTimeoutSecs 单次内部调用的默认整体超时（含重试）。
	DefaultTimeoutSecs = 30
	// maxFailuresPerChannel 单渠道（URL×Key 组合维度）最大失败次数，达到即换渠道/放弃。
	// 与 visionlayer 的 describeImagesOnChannel 同值。
	maxFailuresPerChannel = 2
	// DefaultMaxTokens 内部调用回复上限。闸门与助手都只需要短回复。
	DefaultMaxTokens = 2048
	// 同时限制传输体与解压后的响应，避免超时窗口内的异常响应耗尽内存。
	maxResponseBodyBytes = 2 << 20
)

// Caller 承载一次内部调用所需的依赖。main.go 组装一次、全程复用；
// 各方法并发安全（依赖的 ConfigManager / scheduler 均自带同步）。
type Caller struct {
	EnvConfig        *config.EnvConfig
	CfgManager       *config.ConfigManager
	ChannelScheduler *scheduler.ChannelScheduler
	// RequestLogStore 请求日志存储（装配层注入）。
	// 未注入时不记录请求索引；调度器不负责定位内部调用的日志存储。
	RequestLogStore *metrics.RequestLogStore
	// TimeoutSecs 单次 Call 的整体超时；0 取 DefaultTimeoutSecs。
	TimeoutSecs int
	// RankModels 由装配层按协议及已记录成功率返回可用的渠道模型顺序。
	RankModels func(context.Context, string) ([]RankedModel, error)
}

type RankedModel struct {
	ChannelID string
	Model     string
}

var ErrNoAvailableChannel = errors.New("没有可用的内部调用渠道")

func IsModelUnavailable(err error) bool {
	var attempt *gateAttemptError
	return errors.Is(err, ErrNoAvailableChannel) ||
		(errors.As(err, &attempt) && upstreamreq.ClassifyResponseError(attempt.Body) == upstreamreq.ErrorModelUnsupported)
}

func canRetryGlobal(err error) bool {
	if upstreamcontrol.IsLocalError(err) {
		return false
	}
	var attempt *gateAttemptError
	if !errors.As(err, &attempt) {
		return true
	}
	switch upstreamreq.ClassifyResponseError(attempt.Body) {
	case upstreamreq.ErrorRequestRejected:
		return false
	case upstreamreq.ErrorModelUnsupported, upstreamreq.ErrorCredential:
		return true
	default:
		return isRetryable(err)
	}
}

// CallGlobal 优先使用配置渠道，失败后按同协议的成功率排名切换渠道模型。
func (c *Caller) CallGlobal(ctx context.Context, settings config.GlobalAISettings, prompt Prompt) (*CallResult, error) {
	if c == nil || c.CfgManager == nil {
		return nil, fmt.Errorf("内部调用器未初始化")
	}
	if !settings.Enabled {
		return nil, fmt.Errorf("全局 AI 未启用")
	}
	if err := config.ValidateGlobalAISettings(settings); err != nil {
		return nil, err
	}
	kind, err := globalAIKind(settings.Protocol)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeoutDuration())
	defer cancel()
	prompt.Protocol = "chat"
	prompt.ChannelKind = kind
	prompt.PoolID = ""
	prompt.Model = settings.Model
	prompt.ModelMode = ModelMapped
	prompt.AllowUnlistedModel = false
	prompt.SingleChannel = true
	result, callErr := c.Call(ctx, settings.ChannelID, prompt)
	if callErr == nil {
		return result, nil
	}
	if !settings.RetryOnFailure || ctx.Err() != nil || !canRetryGlobal(callErr) {
		return nil, callErr
	}
	if c.RankModels == nil {
		return nil, errors.Join(callErr, fmt.Errorf("全局 AI 成功率查询未初始化"))
	}
	ranked, err := c.RankModels(ctx, settings.Protocol)
	if err != nil {
		return nil, errors.Join(callErr, fmt.Errorf("读取全局 AI 渠道成功率失败: %w", err))
	}
	failed := map[string]bool{settings.ChannelID: true}
	attempts := 1
	for _, candidate := range ranked {
		if attempts >= maxChannelAttempts {
			break
		}
		if failed[candidate.ChannelID] {
			continue
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		failed[candidate.ChannelID] = true
		attempts++
		retryPrompt := prompt
		retryPrompt.Model = candidate.Model
		retryPrompt.ModelMode = ModelResolved
		retryPrompt.AllowUnlistedModel = true
		result, err = c.Call(ctx, candidate.ChannelID, retryPrompt)
		if err == nil {
			return result, nil
		}
		callErr = errors.Join(callErr, err)
		if !canRetryGlobal(err) {
			break
		}
	}
	return nil, callErr
}

func globalAIKind(protocol string) (scheduler.ChannelKind, error) {
	switch protocol {
	case "messages":
		return scheduler.ChannelKindMessages, nil
	case "responses":
		return scheduler.ChannelKindResponses, nil
	case "chat":
		return scheduler.ChannelKindChat, nil
	case "gemini":
		return scheduler.ChannelKindGemini, nil
	default:
		return "", fmt.Errorf("全局 AI 协议无效: %q", protocol)
	}
}

// CallResult 是一次内部调用的结果。
type CallResult struct {
	Text        string
	StopReason  string
	Usage       *types.Usage
	RequestID   string
	Model       string
	ChannelName string
}

// CallMetadata 只用于日志关联，不会发送给上游模型。
type CallMetadata struct {
	RequestID       string
	ParentRequestID string
	ConversationID  string
	APIType         string
}

type callLogContext struct {
	CallMetadata
	firstTokenMs int64
	stream       bool
	recorded     bool
	sent         bool
	sentErr      error
}

// Call 在选中渠道上发起单轮调用并返回完整文本。prompt 是 Claude Messages 格式的
// 请求参数（system / messages），由 provider 按渠道 ServiceType 转换为对应上游协议。
// 渠道由 PickChannel 的规则决定：channelID 为空时自动按四协议优先级复用主链路
// 编排（prompt.Model 作为分组匹配词参与选路，空模型走兜底分组）；渠道级失败
// （模型解析失败、全部 Key/URL 尝试失败等）会换渠道重选，直至整体超时。
func (c *Caller) Call(ctx context.Context, channelID string, prompt Prompt) (result *CallResult, err error) {
	if c == nil {
		return nil, fmt.Errorf("内部调用器未初始化")
	}
	if c.CfgManager == nil {
		return nil, fmt.Errorf("内部调用器未绑定配置管理器")
	}
	if c.ChannelScheduler == nil {
		return nil, fmt.Errorf("内部调用器未绑定渠道调度器")
	}
	if prompt.ModelMode != ModelChannelDefault && prompt.ModelMode != ModelMapped && prompt.ModelMode != ModelResolved {
		return nil, fmt.Errorf("无效的内部调用模型模式: %q", prompt.ModelMode)
	}
	trace := &callLogContext{CallMetadata: prompt.Metadata}
	if trace.RequestID == "" {
		trace.RequestID = "llmgate-" + logger.NewRequestID()
	}
	if trace.APIType == "" {
		trace.APIType = "llmgate"
	}
	startedAt := time.Now()
	defer func() {
		// 已发送失败后遇到繁忙候选，不得被调用方当作完全未发送而退还预算。
		if trace.sentErr != nil && errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
			err = fmt.Errorf("内部调用已发送请求后失败: %w；后续渠道暂忙: %v", trace.sentErr, err)
		}
		// 选渠前失败也要有记录，不能只记成功发到上游的调用。
		if err != nil && !trace.recorded && c.ChannelScheduler != nil {
			if store := c.RequestLogStore; store != nil {
				store.Record(metrics.RequestLogEntry{
					RequestID:       trace.RequestID,
					AttemptID:       trace.RequestID + "-unavailable",
					APIType:         trace.APIType,
					Model:           prompt.Model,
					Status:          "failed",
					DurationMs:      time.Since(startedAt).Milliseconds(),
					ErrorType:       "internal_call",
					ErrorMessage:    truncateBody([]byte(sensitive.RedactAuditText(err.Error()))),
					ConversationID:  trace.ConversationID,
					ParentRequestID: trace.ParentRequestID,
				})
			}
		}
	}()
	if c.EnvConfig != nil && c.EnvConfig.Current().EnableRequestLogs && trace.APIType != "cmd_gate" && trace.APIType != "ai_search" {
		body, bodyErr := buildClaudeRequestBody(prompt.Model, prompt)
		if bodyErr != nil {
			return nil, bodyErr
		}
		logger.RecordTraffic(logger.TrafficLog{
			RequestID: trace.RequestID,
			APIType:   trace.APIType,
			Phase:     logger.PhaseClientRequest,
			Body:      string(body),
		})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(upstreamcontrol.WithScope(ctx), c.timeoutDuration())
	defer cancel()
	kinds, err := protocolKinds(prompt.Protocol)
	if err != nil {
		return nil, err
	}
	if prompt.ChannelKind != "" {
		if !slices.Contains(kinds, prompt.ChannelKind) {
			return nil, fmt.Errorf("内部调用渠道类型 %q 与协议 %q 不兼容", prompt.ChannelKind, prompt.Protocol)
		}
		kinds = []scheduler.ChannelKind{prompt.ChannelKind}
	}
	if err := c.restrictResolvedModelChannels(channelID, &prompt); err != nil {
		return nil, err
	}

	// channelID 显式指定代表用户意图：不换渠道，选不中即失败。
	if channelID != "" {
		selection, err := pickChannelForScope(callCtx, c.CfgManager, c.ChannelScheduler, channelID, prompt.Model, nil, kinds, prompt.PoolID)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNoAvailableChannel, err)
		}
		return c.callOnChannel(callCtx, selection, prompt, trace)
	}

	// 自动模式：渠道级失败（模型解析失败、渠道整体尝试失败）换渠道重选。
	// 失败渠道以 (kind, channelIndex) 记账传入选渠，调度器按 failedChannels
	// 语义跳过，自然推进到下一渠道 / 下一协议。
	failed := make(map[scheduler.ChannelKind]map[int]bool)
	for _, ref := range prompt.ExcludedChannels {
		upstreams, _, configErr := c.CfgManager.GetChannelConfig(string(ref.Kind))
		if configErr != nil {
			return nil, fmt.Errorf("排除渠道类型无效: %w", configErr)
		}
		for index := range upstreams {
			if upstreams[index].ID == ref.ID {
				if failed[ref.Kind] == nil {
					failed[ref.Kind] = make(map[int]bool)
				}
				failed[ref.Kind][index] = true
			}
		}
	}
	attempts := maxChannelAttempts
	if prompt.SingleChannel {
		attempts = 1
	}
	var lastErr error
	for range attempts {
		selection, err := pickChannelForScope(callCtx, c.CfgManager, c.ChannelScheduler, "", prompt.Model, failed, kinds, prompt.PoolID)
		if err != nil {
			if lastErr != nil {
				return nil, fmt.Errorf("%w（换渠道重试后仍失败）", lastErr)
			}
			return nil, fmt.Errorf("%w: %w", ErrNoAvailableChannel, err)
		}
		result, callErr := c.callOnChannel(callCtx, selection, prompt, trace)
		if callErr == nil {
			return result, nil
		}
		lastErr = callErr
		if callCtx.Err() != nil {
			return nil, callErr
		}
		if !c.CfgManager.GetFuzzyModeEnabledForProtocol(string(selection.Kind)) {
			return nil, callErr
		}
		if failed[selection.Kind] == nil {
			failed[selection.Kind] = make(map[int]bool)
		}
		failed[selection.Kind][selection.ChannelIndex] = true
	}
	if lastErr != nil {
		return nil, fmt.Errorf("内部调用尝试 %d 个渠道均失败: %w", attempts, lastErr)
	}
	return nil, fmt.Errorf("内部调用失败")
}

// maxChannelAttempts 自动模式下最多尝试的渠道数（跨 kind 聚合）。
const maxChannelAttempts = 4

// PreviewChannel 返回当前配置下内部调用会命中的渠道（不实际发送请求），
// 用于可用性探测与状态展示。选渠产生的许可（in-flight 预留 + 半开探测
// 名额）在此立即释放（探测不记账，中性释放名额）。
func (c *Caller) PreviewChannel(ctx context.Context, channelID string, model string) (*SelectedChannel, error) {
	if c == nil || c.CfgManager == nil {
		return nil, fmt.Errorf("内部调用器未初始化")
	}
	selection, err := PickChannel(ctx, c.CfgManager, c.ChannelScheduler, channelID, model, nil)
	if err != nil {
		return nil, err
	}
	// 探测只预览不真正请求：立即释放许可（探测名额中性释放，不改变健康度）。
	if selection.Permit != nil {
		selection.Permit.Release()
		selection.Permit = nil
	}
	return selection, nil
}

// Prompt 描述一次内部调用的输入。Model 为空时使用渠道 DefaultModel。
type Prompt struct {
	Model    string
	System   string
	Messages []PromptMessage
	Metadata CallMetadata
	// MaxTokens 为 0 时取 DefaultMaxTokens。
	MaxTokens       int
	ReasoningEffort string
	Stream          bool
	// Protocol 为空/chat 时使用对话 API；decisions 使用原生决策格式，systemone 仅兼容旧配置。
	Protocol string
	// ChannelKind 限定入口渠道池，自动选渠及换渠重试也不得跨池。
	ChannelKind scheduler.ChannelKind
	// PoolID 非空时仅在人工指定的分组内调度和重试。
	PoolID string
	// ExcludedChannels 是自动选渠时跳过的稳定渠道；仅内部调用路由使用。
	ExcludedChannels []ChannelRef
	// SingleChannel 限制自动选渠只尝试一个渠道。
	SingleChannel bool
	// ModelMode 显式区分渠道默认、映射后覆盖和已解析的实际模型。
	ModelMode ModelSelectionMode
	// AllowUnlistedModel 仅用于人工指定入口与渠道，允许直传未登记的实际模型。
	// 历史渠道回放不设置此项，仍校验其模型归属。
	AllowUnlistedModel bool
	Decision           *DecisionQuestion
}

type ChannelRef struct {
	Kind scheduler.ChannelKind
	ID   string
}

type PromptMessage struct {
	Role    string // "user" / "assistant"
	Content string
}

func (c *Caller) callOnChannel(ctx context.Context, selection *SelectedChannel, prompt Prompt, trace *callLogContext) (result *CallResult, err error) {
	// 结束时统一释放选渠许可：健康结果恰好记账一次（成功 / 失败，
	// 取消按中性），随后幂等释放 in-flight 预留；未记账的探测名额按中性释放。
	// 与主链路 multi_channel_failover 的口径一致。
	defer func() {
		if selection == nil || selection.Permit == nil {
			return
		}
		var rateLimitErr *gateAttemptError
		rateLimited := asGateAttemptError(err, &rateLimitErr) && rateLimitErr.StatusCode == http.StatusTooManyRequests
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
			if asGateAttemptError(attemptErr, &responseErr) && responseErr.StatusCode == 0 {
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
	Body       []byte
	Err        error
	message    string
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
	if !asGateAttemptError(err, &gateErr) || gateErr == nil {
		// 网络错误等非上游响应失败：值得换 Key/URL 重试。
		return true
	}
	if gateErr.StatusCode == 0 {
		return true
	}
	if upstreamreq.IsNonRetryableUpstreamErrorBody(gateErr.Body) {
		return false
	}
	retryable, _ := upstreamreq.ClassifyUpstreamStatus(gateErr.StatusCode)
	return retryable
}

func asGateAttemptError(err error, target **gateAttemptError) bool {
	for err != nil {
		if typed, ok := err.(*gateAttemptError); ok {
			*target = typed
			return true
		}
		unwrapper, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = unwrapper.Unwrap()
	}
	return false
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
	trace.sent = false
	trace.firstTokenMs = 0
	trace.stream = false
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
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", http.StatusServiceUnavailable, false, attemptStart, "local_admission", requestErr.Error(), retried, nil)
		return nil, requestErr
	}
	var streamed *types.ClaudeResponse
	var body []byte
	statusCode, errorType := 0, "network"
	if requestErr == nil {
		defer response.Body.Close()
		statusCode, errorType = response.StatusCode, "read_response"
		if statusCode >= 200 && statusCode < 300 && strings.Contains(response.Header.Get("Content-Type"), "text/event-stream") {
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
		if request.Context().Err() != nil {
			c.recordFinalizeNeutral(baseURL, apiKey, selection, metricsRequestID)
			c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "cancelled", statusCode, false, attemptStart, "cancelled", request.Context().Err().Error(), retried, nil)
			return nil, request.Context().Err()
		}
		c.recordFinalizeFailure(baseURL, apiKey, selection, metricsRequestID)
		c.ChannelScheduler.MarkURLFailure(selection.Kind, selection.ChannelIndex, baseURL)
		err := &gateAttemptError{Err: requestErr, message: redactCallText(requestErr.Error(), apiKey)}
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", statusCode, false, attemptStart, errorType, requestErr.Error(), retried, nil)
		return nil, err
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		if response.StatusCode == http.StatusTooManyRequests {
			c.recordFinalizeNeutral(baseURL, apiKey, selection, metricsRequestID)
		} else {
			c.recordFinalizeFailure(baseURL, apiKey, selection, metricsRequestID)
			if upstreamreq.IsEndpointFailure(response.StatusCode, body) {
				c.ChannelScheduler.MarkURLFailure(selection.Kind, selection.ChannelIndex, baseURL)
			}
		}
		err := &gateAttemptError{
			StatusCode: response.StatusCode,
			Body:       body,
			Err: fmt.Errorf("内部调用渠道 %q 返回 HTTP %d（协议=%s，模型=%s，URL=%s）: %s",
				upstream.Name, response.StatusCode, upstream.ServiceType, model, baseURL, truncateBody([]byte(redactCallText(string(body), apiKey)))),
		}
		err.message = redactCallText(err.Err.Error(), apiKey)
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", response.StatusCode, false, attemptStart, "upstream", string(body), retried, nil)
		return nil, err
	}
	claudeResponse := streamed
	var convertErr error
	if claudeResponse == nil {
		claudeResponse, convertErr = convertResponse(&types.ProviderResponse{StatusCode: response.StatusCode, Headers: response.Header, Body: body})
	}
	if convertErr != nil {
		c.recordFinalizeFailure(baseURL, apiKey, selection, metricsRequestID)
		if !upstreamreq.IsUpstreamErrorEnvelope(body) || upstreamreq.IsEndpointFailure(response.StatusCode, body) {
			c.ChannelScheduler.MarkURLFailure(selection.Kind, selection.ChannelIndex, baseURL)
		}
		err := fmt.Errorf("解析内部调用响应失败: %w", convertErr)
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", response.StatusCode, false, attemptStart, "response_processing", err.Error(), retried, nil)
		return nil, &gateAttemptError{Err: err, message: redactCallText(err.Error(), apiKey)}
	}
	result := types.ClaudeResponseText(claudeResponse)
	if result == "" {
		c.recordFinalizeFailure(baseURL, apiKey, selection, metricsRequestID)
		err := fmt.Errorf("内部调用渠道 %q 未返回文字结果", upstream.Name)
		c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "failed", response.StatusCode, false, attemptStart, "empty_response", err.Error(), retried, nil)
		return nil, err
	}
	c.ChannelScheduler.RecordRequestFinalizeSuccess(baseURL, apiKey, selection.ChannelIndex, metricsRequestID, claudeResponse.Usage, selection.Kind)
	c.ChannelScheduler.RecordRequestEnd(baseURL, apiKey, selection.ChannelIndex, selection.Kind)
	c.ChannelScheduler.MarkURLSuccess(selection.Kind, selection.ChannelIndex, baseURL)
	c.recordAttempt(selection, upstream, trace, attemptID, model, baseURL, apiKey, "completed", response.StatusCode, true, attemptStart, "", "", retried, claudeResponse.Usage)
	return &CallResult{Text: result, StopReason: claudeResponse.StopReason, Usage: claudeResponse.Usage, RequestID: trace.RequestID, Model: model, ChannelName: upstream.Name}, nil
}

func (c *Caller) recordFinalizeFailure(baseURL, apiKey string, selection *SelectedChannel, metricsRequestID uint64) {
	c.ChannelScheduler.RecordRequestFinalizeFailure(baseURL, apiKey, selection.ChannelIndex, metricsRequestID, selection.Kind)
	c.ChannelScheduler.RecordRequestEnd(baseURL, apiKey, selection.ChannelIndex, selection.Kind)
}

func (c *Caller) recordFinalizeNeutral(baseURL, apiKey string, selection *SelectedChannel, metricsRequestID uint64) {
	if manager := c.ChannelScheduler.MetricsManager(selection.Kind); manager != nil {
		manager.RecordRequestFinalizeNeutral(baseURL, apiKey, selection.ChannelIndex, metricsRequestID)
	}
	c.ChannelScheduler.RecordRequestEnd(baseURL, apiKey, selection.ChannelIndex, selection.Kind)
}

func readBoundedResponse(response *http.Response) ([]byte, error) {
	read := func(reader io.Reader) ([]byte, error) {
		body, err := io.ReadAll(io.LimitReader(reader, maxResponseBodyBytes+1))
		if err != nil {
			return nil, fmt.Errorf("读取内部调用响应失败: %w", err)
		}
		if len(body) > maxResponseBodyBytes {
			return nil, fmt.Errorf("内部调用响应超过 %d 字节上限", maxResponseBodyBytes)
		}
		return body, nil
	}
	body, err := read(response.Body)
	if err != nil {
		return nil, err
	}
	encoding := codec.GetContentEncoding(response.Header)
	if encoding == "" && len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
		// 兼容漏写 gzip 响应头的上游，同时保留其他已支持的编码。
		encoding = "gzip"
	}
	if encoding == "" {
		return body, nil
	}
	decoded, _, err := codec.DecompressBodyWithLimit(encoding, body, maxResponseBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("解压内部调用响应失败: %w", err)
	}
	return decoded, nil
}

func (c *Caller) timeoutDuration() time.Duration {
	timeout := c.TimeoutSecs
	if timeout <= 0 {
		timeout = DefaultTimeoutSecs
	}
	return time.Duration(timeout) * time.Second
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

func (c *Caller) recordAttempt(
	selection *SelectedChannel,
	upstream *config.UpstreamConfig,
	trace *callLogContext,
	attemptID, model, baseURL, apiKey, status string,
	statusCode int,
	success bool,
	startedAt time.Time,
	errorType, errorMessage string,
	retried bool,
	usage *types.Usage,
) {
	if c.ChannelScheduler == nil || selection == nil || upstream == nil {
		return
	}
	trace.recorded = true
	tokens, err := tokenusage.AttemptNumbers(usage)
	if err != nil {
		log.Printf("[LLMGate-Usage] requestId=%s 用量数据异常: %v", trace.RequestID, err)
	}
	entry := metrics.ChannelLog{
		RequestID:           trace.RequestID,
		AttemptID:           attemptID,
		Timestamp:           time.Now().Format(time.RFC3339Nano),
		Status:              status,
		StatusCode:          statusCode,
		Success:             success,
		DurationMs:          time.Since(startedAt).Milliseconds(),
		APIType:             trace.APIType,
		Model:               model,
		InputTokens:         int(tokens.Input),
		InputTotalTokens:    tokens.InputTotal,
		OutputTokens:        usageOutputTokens(usage),
		CacheCreationTokens: int(tokens.CacheCreation),
		CacheReadTokens:     int(tokens.CacheRead),
		ChannelIndex:        selection.ChannelIndex,
		ChannelName:         upstream.Name,
		BaseURL:             baseURL,
		KeyMask:             codec.MaskAPIKey(apiKey),
		ErrorType:           errorType,
		ErrorMessage:        truncateBody([]byte(redactCallText(errorMessage, apiKey))),
		Retried:             retried,
		Stream:              trace.stream,
	}
	if store := c.ChannelScheduler.GetChannelLogStore(selection.Kind); store != nil {
		store.Record(&entry)
	}
	if store := c.RequestLogStore; store != nil {
		var sample *availability.Sample
		switch errorType {
		case "build_request", "request_body", "local_admission":
			// 未发出请求时不创建上游可用性样本。
		default:
			if trace.sent && upstream.ID != "" && model != "" {
				identityUpstream := upstream.Clone()
				identityUpstream.BaseURL = baseURL
				outcome, reason := availability.Classify(success, statusCode, errorType, errorMessage)
				sample = &availability.Sample{Kind: string(selection.Kind), ChannelID: upstream.ID, Model: model,
					CandidateID: identityUpstream.RequestIdentity(apiKey).Fingerprint(), Outcome: outcome, Reason: reason}
			}
		}
		store.Record(metrics.RequestLogEntry{
			Availability:        sample,
			RequestID:           entry.RequestID,
			AttemptID:           entry.AttemptID,
			Timestamp:           entry.Timestamp,
			APIType:             entry.APIType,
			Status:              entry.Status,
			StatusCode:          entry.StatusCode,
			Success:             entry.Success,
			DurationMs:          entry.DurationMs,
			FirstTokenMs:        trace.firstTokenMs,
			Stream:              trace.stream,
			Model:               entry.Model,
			ResolvedModel:       entry.Model,
			InputTokens:         entry.InputTokens,
			InputTotalTokens:    entry.InputTotalTokens,
			OutputTokens:        entry.OutputTokens,
			CacheCreationTokens: entry.CacheCreationTokens,
			CacheReadTokens:     entry.CacheReadTokens,
			ChannelIndex:        entry.ChannelIndex,
			ChannelName:         entry.ChannelName,
			BaseURL:             entry.BaseURL,
			KeyMask:             entry.KeyMask,
			ErrorType:           entry.ErrorType,
			ErrorMessage:        entry.ErrorMessage,
			Retried:             entry.Retried,
			ConversationID:      trace.ConversationID,
			ParentRequestID:     trace.ParentRequestID,
		})
	}
}

func usageOutputTokens(usage *types.Usage) int {
	if usage == nil {
		return 0
	}
	return usage.OutputTokens
}

func truncateBody(body []byte) string {
	return utils.TruncateRunes(string(body), 512)
}

func redactCallText(text, apiKey string) string {
	if apiKey != "" {
		text = strings.ReplaceAll(text, apiKey, codec.MaskAPIKey(apiKey))
	}
	return sensitive.RedactAuditText(codec.RedactSensitivePlaceholdersForLog(text))
}
