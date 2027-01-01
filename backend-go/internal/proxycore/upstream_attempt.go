// 单次上游尝试的契约与观测侧。
// 本文件定义调用契约（UpstreamAttempt 与回调类型）、命名结果，以及单次尝试的状态载体、
// 错误分类决策、日志/用量记录与构建入口；不参与重试循环本身。

package proxycore

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/metrics"
)

// NextAPIKeyFunc 返回下一个可用 API key（按 failover 策略）
type NextAPIKeyFunc func(upstream *config.UpstreamConfig, failedKeys map[string]bool) (string, error)

// BuildRequestFunc 构建上游请求（upstreamCopy.BaseURL 已写入当前尝试的 BaseURL）
type BuildRequestFunc func(c *ProxyContext, upstreamCopy *config.UpstreamConfig, apiKey string) (*http.Request, error)

// DeprioritizeKeyFunc 对 quota 相关失败的 key 做降级（实现可选择是否记录日志）
type DeprioritizeKeyFunc func(apiKey string)

// HandleSuccessFunc 处理成功响应（负责写回客户端），并返回 usage（可为 nil）。
// resp.Body 的所有权在调用方：回调返回后由上游尝试统一关闭（upstream_attempt_mapped.go），
// 实现方只消费响应，不要再关一次；需要提前中断读取时按流式取消路径处理。
type HandleSuccessFunc func(c *ProxyContext, resp *http.Response, upstreamCopy *config.UpstreamConfig, apiKey string) (*types.Usage, error)

// UpstreamAttempt 聚合一次上游故障转移所需的依赖、目标和协议回调。
// Context、回调和观测字段属于单次请求生命周期，不应被长期保存。
type UpstreamAttempt struct {
	Context            *ProxyContext
	EnvConfig          *config.EnvConfig
	ConfigManager      *config.ConfigManager
	ChannelScheduler   *scheduler.ChannelScheduler
	Kind               scheduler.ChannelKind
	APIType            string
	MetricsManager     *metrics.MetricsManager
	Upstream           *config.UpstreamConfig
	RequestedModel     string
	AllowModelFailover bool
	URLResults         []urlhealth.Candidate
	RequestBody        []byte
	IsStream           bool
	// RequestTimeoutOverride 是入口按请求指定的超时（如生图）；零表示沿用发送时的全局请求超时。
	RequestTimeoutOverride time.Duration
	NextAPIKey             NextAPIKeyFunc
	BuildRequest           BuildRequestFunc
	DeprioritizeKey        DeprioritizeKeyFunc
	MarkURLFailure         func(url string)
	MarkURLSuccess         func(url string)
	HandleSuccess          HandleSuccessFunc
	LogContext             AttemptLogContext

	// SkipVisionLayer 用于 compact 控制请求：保留内容安全钩子，不发起视觉辅助调用。
	SkipVisionLayer bool
}

// channelHealthResult 渠道级健康结果。它回答"本次渠道尝试对渠道
// 健康度意味着什么"，与"客户端响应是否已写回"（Handled）和"接下来如何
// 重试"（FailoverError 是否存在）正交，不能由 SuccessKey 是否为空或
// LastError 是否为 nil 推断。
type channelHealthResult = scheduler.ChannelHealthOutcome

const (
	// channelHealthUnset 表示本次没有产生有效尝试或结果未确定（如预检失败、
	// 未选中渠道），调用方不应据此记账；记账属于契约错误。
	channelHealthUnset = scheduler.ChannelHealthUnset
	// channelHealthSuccess 最终成功（含前面有候选失败）。
	channelHealthSuccess = scheduler.ChannelHealthSuccess
	// channelHealthFailure 可重试的真实故障耗尽渠道内候选，或已提交响应后的
	// 真实上游中断。
	channelHealthFailure = scheduler.ChannelHealthFailure
	// channelHealthNeutral 中性结束：内容审核拒绝、客户端取消、容量耗尽、
	// 本地构建/检查错误、不可重试的请求参数错误。不改变渠道健康度。
	channelHealthNeutral = scheduler.ChannelHealthNeutral
)

// UpstreamAttemptResult 是一次上游尝试的命名结果，避免调用方依赖位置返回值。
type UpstreamAttemptResult struct {
	// Attempted 表示至少选出过一个可用的 URL/Key 组合并开始准备请求，含映射目标。
	Attempted bool
	// Handled 表示是否已向客户端写回响应（成功，或不值得故障转移的错误）。
	Handled bool
	// SuccessKey 是成功的 Key；匿名渠道成功时仍为空，以 Health 判定成功。
	SuccessKey string
	// SuccessBaseURLIdx 是成功 BaseURL 的原始索引，用于指标记录。
	SuccessBaseURLIdx int
	// FailoverError 是最后一次可故障转移的上游错误，供多渠道聚合错误使用。
	FailoverError *FailoverError
	// Usage 是本次尝试的用量统计，可能为 nil。
	Usage *types.Usage
	// LastError 是最后一次底层错误，用于日志与上层判断。
	LastError error
	// Health 是本渠道的最终健康结果。渠道级熔断记账只消费该字段，
	// 不得从 SuccessKey / LastError 推断。
	Health channelHealthResult
	// AbortFailover 表示本次失败不允许转入正常调度的下一渠道，外壳应立即按
	// LastError 结束请求（例如映射指定的目标渠道不可用且未启用 Fuzzy 模式）。
	AbortFailover bool
}

func handledNeutral(err error) UpstreamAttemptResult {
	return UpstreamAttemptResult{Handled: true, Health: channelHealthNeutral, LastError: err}
}

// withHealth 返回带渠道健康结果的副本。
// 各出口在明确本渠道结束原因时调用；未调用时 Health 保持 Unset，即不携带渠道健康结论。
func (r UpstreamAttemptResult) withHealth(h channelHealthResult) UpstreamAttemptResult {
	r.Health = h
	return r
}

// withAbortFailover 返回标记为"不再故障转移"的副本（见 UpstreamAttemptResult.AbortFailover）。
func (r UpstreamAttemptResult) withAbortFailover() UpstreamAttemptResult {
	r.AbortFailover = true
	return r
}

type AttemptLogContext struct {
	ChannelIndex                      int
	Model                             string
	ConversationID                    string
	LogStore                          *metrics.ChannelLogStore
	RequestLogStore                   *metrics.RequestLogStore
	AllowContentPolicyChannelFailover bool
}

// 构建和交付沿用入口协议，指标和渠道操作采用实际选择的渠道。
func (req protocolRequest) buildProtocolAttempt(selection *scheduler.SelectionResult, urls []urlhealth.Candidate) UpstreamAttempt {
	c, cfg, sch, spec := req.c, req.cfgManager, req.channelScheduler, req.spec
	kind, index, up := selection.Kind, selection.ChannelIndex, selection.Upstream
	body, start := req.bodyBytes, req.startTime
	c.Request = c.Request.WithContext(upstreamcontrol.WithScope(c.Request.Context()))
	attempt := UpstreamAttempt{
		Context:            c,
		EnvConfig:          req.envCfg,
		ConfigManager:      cfg,
		ChannelScheduler:   sch,
		Kind:               kind,
		APIType:            spec.LogName,
		MetricsManager:     sch.MetricsManager(kind),
		Upstream:           up,
		RequestedModel:     req.model,
		AllowModelFailover: cfg.GetFuzzyModeEnabledForProtocol(string(kind)),
		RequestBody:        body,
		IsStream:           req.stream,
		URLResults:         urls,
		LogContext: AttemptLogContext{
			ChannelIndex:    index,
			Model:           req.model,
			ConversationID:  req.conversationID,
			LogStore:        sch.GetChannelLogStore(kind),
			RequestLogStore: c.Services.RequestLogs,
		},
	}
	attempt.NextAPIKey = func(up *config.UpstreamConfig, failedKeys map[string]bool) (string, error) {
		return cfg.GetNextAPIKey(up, failedKeys, spec.LogName)
	}
	if spec.BuildUpstreamRequest != nil {
		attempt.BuildRequest = func(c *ProxyContext, upstreamCopy *config.UpstreamConfig, apiKey string) (*http.Request, error) {
			return spec.BuildUpstreamRequest(c, upstreamCopy, apiKey, body)
		}
	}
	if spec.HandleSuccess != nil {
		attempt.HandleSuccess = func(c *ProxyContext, resp *http.Response, upstreamCopy *config.UpstreamConfig, apiKey string) (*types.Usage, error) {
			return spec.HandleSuccess(c, resp, upstreamCopy, apiKey, body, start)
		}
	}
	if spec.RequestTimeoutOverride != nil {
		if timeout := spec.RequestTimeoutOverride(body); timeout > 0 {
			attempt.RequestTimeoutOverride = timeout
		}
	}
	if up.BuiltinProvider == "" {
		attempt.DeprioritizeKey = keyDeprioritizer(cfg, kind, index, spec.LogName)
	}
	return attempt
}

func keyDeprioritizer(cfg *config.ConfigManager, kind scheduler.ChannelKind, index int, apiType string) func(string) {
	return func(apiKey string) {
		if err := cfg.MoveChannelKeyBottom(string(kind), index, apiKey); err != nil {
			log.Printf("[%s-Key] 警告: 密钥降级失败: %v", apiType, err)
		}
	}
}

type attemptObservation struct {
	ProfileRequestID uint64
	RequestID        uint64
}

// attemptLifecycle 绑定单次候选尝试的观测身份和终结责任。
// 该对象只存在于当前请求的单次尝试范围内，不跨请求保存。
type attemptLifecycle struct {
	activity     *scheduler.ChannelScheduler
	profiles     *metrics.ProfileManager
	metrics      *metrics.MetricsManager
	kind         scheduler.ChannelKind
	channelIndex int
	baseURL      string
	apiKey       string
	observation  attemptObservation
}

type upstreamCapabilityState struct {
	disablePromptCacheKey   bool
	requireReasoningContent bool
}

// upstreamFailoverState 保存一次故障转移请求跨 BaseURL 的结果状态。
// Key 失败和同候选重试状态仍由 candidateRetryState 按 BaseURL 独立维护。
type upstreamFailoverState struct {
	preparationErr         error
	lastError              error
	lastFailoverError      *FailoverError
	deprioritizeCandidates map[string]bool
	// 本地准入、模型容量和默认限流沿用中性记账，普通构建失败只排除当前候选。
	neutralTermination bool
}

func newUpstreamFailoverState() upstreamFailoverState {
	return upstreamFailoverState{
		deprioritizeCandidates: make(map[string]bool),
	}
}

// markNeutralTermination 记录一次明确的中性结束原因。
// 已标记为中性后不再被普通 Key 失败覆盖。
func (s *upstreamFailoverState) markNeutralTermination() {
	s.neutralTermination = true
}

func newUpstreamCapabilityState(upstream *config.UpstreamConfig) upstreamCapabilityState {
	return upstreamCapabilityState{
		disablePromptCacheKey:   upstream.DisablePromptCacheKey,
		requireReasoningContent: upstream.RequireReasoningContent,
	}
}

func (a UpstreamAttempt) startAttemptObservation(baseURL, apiKey string) attemptObservation {
	a.ChannelScheduler.RecordRequestStart(baseURL, apiKey, a.LogContext.ChannelIndex, a.Kind)
	resolvedModel := config.ResolveUpstreamModel(a.LogContext.Model, a.Upstream)
	profileRequestID := nextProfileRequestID()
	if pm := a.ChannelScheduler.GetProfileManager(); pm != nil {
		pm.StartRequest(baseURL, a.Upstream.APIKeys, resolvedModel, metrics.ProfileIdentity{Kind: string(a.Kind), ID: a.Upstream.ID, Index: a.LogContext.ChannelIndex}, profileRequestID)
	}
	requestID := a.MetricsManager.RecordRequestConnected(baseURL, apiKey, a.LogContext.ChannelIndex, a.LogContext.Model)
	return attemptObservation{
		ProfileRequestID: profileRequestID,
		RequestID:        requestID,
	}
}

func (a UpstreamAttempt) startAttemptLifecycle(baseURL, apiKey string) attemptLifecycle {
	return attemptLifecycle{
		activity:     a.ChannelScheduler,
		profiles:     a.ChannelScheduler.GetProfileManager(),
		metrics:      a.MetricsManager,
		kind:         a.Kind,
		channelIndex: a.LogContext.ChannelIndex,
		baseURL:      baseURL,
		apiKey:       apiKey,
		observation:  a.startAttemptObservation(baseURL, apiKey),
	}
}

func (l attemptLifecycle) finalizeNeutral() {
	l.metrics.RecordRequestFinalizeNeutral(l.baseURL, l.apiKey, l.channelIndex, l.observation.RequestID)
	l.endNeutralProfile()
}

func (l attemptLifecycle) finalizeClientCancelled() {
	l.metrics.RecordRequestFinalizeClientCancel(l.baseURL, l.apiKey, l.channelIndex, l.observation.RequestID)
	l.endNeutralProfile()
}

func (l attemptLifecycle) endNeutralProfile() {
	l.activity.RecordRequestEnd(l.baseURL, l.apiKey, l.channelIndex, l.kind)
	if pm := l.profiles; pm != nil {
		pm.EndRequestNeutral(l.observation.ProfileRequestID)
	}
}

func (l attemptLifecycle) finalizeFailed() {
	l.metrics.RecordRequestFinalizeFailure(l.baseURL, l.apiKey, l.channelIndex, l.observation.RequestID)
	l.endFailedProfile()
}

// 无视限流只保留失败统计，不污染 Key 的熔断窗口。
func (l attemptLifecycle) finalizeRateLimited() {
	l.metrics.RecordRequestFinalizeRateLimit(l.baseURL, l.apiKey, l.channelIndex, l.observation.RequestID)
	l.endNeutralProfile()
}

// 传输故障影响渠道画像和地址健康，但不能触发单个 Key 的熔断。
func (l attemptLifecycle) finalizeTransportFailure() {
	l.metrics.RecordRequestFinalizeNeutral(l.baseURL, l.apiKey, l.channelIndex, l.observation.RequestID)
	l.endFailedProfile()
}

func (l attemptLifecycle) endFailedProfile() {
	l.activity.RecordRequestEnd(l.baseURL, l.apiKey, l.channelIndex, l.kind)
	if pm := l.profiles; pm != nil {
		pm.EndRequest(l.observation.ProfileRequestID, false, 0)
	}
}

func (l attemptLifecycle) finalizeSuccessful(usage *types.Usage) {
	l.metrics.RecordRequestFinalizeSuccess(l.baseURL, l.apiKey, l.channelIndex, l.observation.RequestID, usage)
	l.activity.RecordRequestEnd(l.baseURL, l.apiKey, l.channelIndex, l.kind)
	if pm := l.profiles; pm != nil {
		var outputTokens int64
		if usage != nil {
			outputTokens = int64(usage.OutputTokens)
		}
		pm.EndRequest(l.observation.ProfileRequestID, true, outputTokens)
	}
}

type upstreamFailureAction uint8

const (
	upstreamFailureRespond upstreamFailureAction = iota
	upstreamFailureTryNextKey
	upstreamFailureTryNextChannel
)

type upstreamFailureDecision struct {
	action       upstreamFailureAction
	quotaRelated bool
	errorType    string
}

type responseProcessingAction uint8

const (
	responseProcessingClientCancelled responseProcessingAction = iota
	responseProcessingContentSafety
	responseProcessingContentSafetyHook
	responseProcessingLocalFailure
	responseProcessingRetryCandidate
	responseProcessingChannelFailure
)

type responseProcessingDecision struct {
	action    responseProcessingAction
	safetyErr *pipeline.ContentSafetyError
	hookErr   *pipeline.ContentSafetyHookError
}

func (a UpstreamAttempt) decideUpstreamFailure(statusCode int, rejection upstreamRejection) upstreamFailureDecision {
	body := rejection.body
	if a.isFreeAttempt() && rejection.failure.Kind == upstreamreq.ErrorModelUnsupported {
		// 明确的模型不存在只淘汰本模型，不提前把 400/404 写给客户端，交给免费池继续选模。
		return upstreamFailureDecision{action: upstreamFailureTryNextKey, errorType: rejection.failure.Reason}
	}
	if a.LogContext.AllowContentPolicyChannelFailover && shouldFailoverToNextChannel(
		body,
		a.ChannelScheduler.GetActiveChannelCountForModel(a.Kind, a.LogContext.Model),
	) {
		return upstreamFailureDecision{
			action:    upstreamFailureTryNextChannel,
			errorType: "content_policy",
		}
	}

	shouldFailover, quotaRelated := ShouldRetryWithNextKey(
		statusCode,
		body,
		a.ConfigManager.GetFuzzyModeEnabledForProtocol(string(a.Kind)),
		a.APIType,
	)
	decision := upstreamFailureDecision{action: upstreamFailureRespond, errorType: rejection.failure.Reason}
	if shouldFailover {
		decision.action = upstreamFailureTryNextKey
		decision.quotaRelated = quotaRelated
	}
	return decision
}

func classifyResponseProcessingError(err error, responseWritten bool) responseProcessingDecision {
	if isClientSideError(err) {
		return responseProcessingDecision{action: responseProcessingClientCancelled}
	}
	var localErr interface{ LocalResponseError() bool }
	if errors.As(err, &localErr) && localErr.LocalResponseError() {
		return responseProcessingDecision{action: responseProcessingLocalFailure}
	}
	if safetyErr := pipeline.ContentSafetyErrorFrom(err); safetyErr != nil {
		return responseProcessingDecision{
			action:    responseProcessingContentSafety,
			safetyErr: safetyErr,
		}
	}
	if hookErr := contentSafetyHookError(err); hookErr != nil {
		return responseProcessingDecision{
			action:  responseProcessingContentSafetyHook,
			hookErr: hookErr,
		}
	}
	// 上游流内失败（response.failed / error 事件）：容量错误按同候选重试处理
	// （与 RetrySameCandidateError 同语义）；其余为真实渠道失败。
	if streamFailed, ok := providers.IsUpstreamStreamFailed(err); ok {
		if streamFailed.Capacity && !responseWritten {
			return responseProcessingDecision{action: responseProcessingRetryCandidate}
		}
		return responseProcessingDecision{action: responseProcessingChannelFailure}
	}
	if isRetrySameCandidateError(err) && !responseWritten {
		return responseProcessingDecision{action: responseProcessingRetryCandidate}
	}
	return responseProcessingDecision{action: responseProcessingChannelFailure}
}

// 失败通知可能触发客户端断开。只保留已经确认的协议、转换或读取故障，不从裸连接错误推断先后。
func hasStreamFailure(err error) bool {
	var event *codec.StreamEventError
	switch {
	case errors.Is(err, codec.ErrStreamIncomplete), errors.Is(err, codec.ErrTruncatedEvent), errors.Is(err, codec.ErrInvalidEvent),
		errors.Is(err, codec.ErrResponseConversion), errors.Is(err, codec.ErrInvalidResponse), types.IsUnsupportedProtocol(err),
		errors.Is(err, codec.ErrEmptyResponse), errors.Is(err, codec.ErrIncompleteResponse),
		errors.Is(err, codec.ErrResponseLimit), errors.Is(err, codec.ErrDecompressedBodyTooLarge), errors.As(err, &event):
		return true
	case errors.Is(err, httpclient.ErrStreamIdleTimeout), errors.Is(err, httpclient.ErrStreamRead):
		return !isClientSideError(err)
	default:
		return false
	}
}

// responseFailureType 不参与重试判定。失败通知的下游写错不能遮住原来的上游错误。
func responseFailureType(err error) string {
	err = responseCause(err)
	if types.IsDownstreamWriteError(err) {
		return "downstream_write"
	}
	if isClientSideError(err) {
		return "client_cancelled"
	}
	if isTransportError(err) {
		return httpclient.BodyErrorType(err, "read_body")
	}
	return httpclient.BodyErrorType(err, "response_processing")
}

func contentSafetyHookError(err error) *pipeline.ContentSafetyHookError {
	var target *pipeline.ContentSafetyHookError
	if errors.As(err, &target) {
		return target
	}
	return nil
}

var attemptLogCounter uint64

var profileRequestCounter uint64

// nextProfileRequestID 生成唯一请求 ID 用于性能画像追踪
func nextProfileRequestID() uint64 {
	return atomic.AddUint64(&profileRequestCounter, 1)
}

func ResetRequestLogFirstToken(c *ProxyContext) {
	if c == nil {
		return
	}
	c.State.firstTokenAt = time.Time{}
}

func MarkRequestLogFirstToken(c *ProxyContext) {
	if c == nil {
		return
	}
	if !c.State.firstTokenAt.IsZero() {
		return
	}
	c.State.firstTokenAt = time.Now()
}

func requestLogFirstTokenMs(c *ProxyContext, start time.Time) int64 {
	if c == nil {
		return 0
	}
	markedAt := c.State.firstTokenAt
	if markedAt.IsZero() || markedAt.Before(start) {
		return 0
	}
	return markedAt.Sub(start).Milliseconds()
}

func recordConversationAttempt(registry *conversation.Registry, kind scheduler.ChannelKind, upstream *config.UpstreamConfig, logCtx AttemptLogContext, isStream bool) {
	if registry == nil || strings.TrimSpace(logCtx.ConversationID) == "" || upstream == nil {
		return
	}
	registry.MarkAttempt(
		logCtx.ConversationID,
		string(kind),
		logCtx.ChannelIndex,
		upstream.Name,
		logCtx.Model,
		config.ResolveUpstreamModel(logCtx.Model, upstream),
		isStream,
	)
}

func (a UpstreamAttempt) recordAttemptLog(
	requestID, baseURL, apiKey, attemptID string,
	start, finishedAt time.Time,
	result attemptResult,
	tokens tokenusage.AttemptTokens,
) {
	c, logCtx, upstream := a.Context, a.LogContext, a.Upstream
	success := result.status == attemptCompleted
	channelName := ""
	resolvedModel := logCtx.Model
	if upstream != nil {
		channelName = upstream.Name
		resolvedModel = config.ResolveUpstreamModel(logCtx.Model, upstream)
	}
	transform := ""
	if strings.TrimSpace(logCtx.Model) != "" && strings.TrimSpace(resolvedModel) != "" && logCtx.Model != resolvedModel {
		transform = logCtx.Model + " -> " + resolvedModel
	}
	timestamp := finishedAt.Format(time.RFC3339Nano)
	durationMs := time.Since(start).Milliseconds()
	firstTokenMs := requestLogFirstTokenMs(c, start)
	var sent *bool
	var responseHeadersMs *int64
	upstreamStatusCode := 0
	var thinkingRepair string
	observation := currentAvailabilityObservation(c)
	if observation != nil {
		thinkingRepair = observation.thinkingRepair
		value := observation.sent
		sent, responseHeadersMs = &value, observation.responseHeadersMs
		upstreamStatusCode = observation.upstreamStatusCode
	}
	sample := availabilitySample(c, success, result.statusCode, result.errorType, result.errorMessage)
	errorMessage := truncateLogMessage(result.errorMessage, 500)
	keyMask := codec.MaskAPIKey(apiKey)
	output := tokenusage.OutputTokens(result.usage)
	var cache5m, cache1h int
	var ttl string
	if usage := result.usage; usage != nil {
		cache5m, cache1h = usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens
		ttl = usage.CacheTTL
	}

	attempt := metrics.AttemptLog{
		RequestID:             requestID,
		AttemptID:             attemptID,
		Timestamp:             timestamp,
		Status:                string(result.status),
		StatusCode:            result.statusCode,
		Success:               success,
		DurationMs:            durationMs,
		APIType:               a.APIType,
		Model:                 logCtx.Model,
		InputTokens:           int(tokens.Input),
		InputTotalTokens:      tokens.InputTotal,
		OutputTokens:          output,
		CacheCreationTokens:   int(tokens.CacheCreation),
		CacheReadTokens:       int(tokens.CacheRead),
		CacheCreation5mTokens: cache5m,
		CacheCreation1hTokens: cache1h,
		ChannelIndex:          logCtx.ChannelIndex,
		ChannelName:           channelName,
		ErrorType:             result.errorType,
		ErrorMessage:          errorMessage,
		Retried:               result.retried,
		Stream:                a.IsStream,
	}
	if logCtx.LogStore != nil {
		logCtx.LogStore.Record(&metrics.ChannelLog{AttemptLog: attempt, BaseURL: baseURL, KeyMask: keyMask})
	}
	if logCtx.RequestLogStore != nil {
		entry := metrics.RequestLogEntry{
			AttemptLog:         attempt,
			ThinkingRepair:     thinkingRepair,
			Availability:       sample,
			FirstTokenMs:       firstTokenMs,
			StartedAt:          start.UnixMilli(),
			UpstreamSent:       sent,
			ResponseHeadersMs:  responseHeadersMs,
			UpstreamStatusCode: upstreamStatusCode,
			TPS:                calculateRequestTPS(output, durationMs, firstTokenMs, a.IsStream),
			ResolvedModel:      resolvedModel,
			Transform:          transform,
			CacheTTL:           ttl,
			BaseURL:            baseURL,
			KeyMask:            keyMask,
			ConversationID:     logCtx.ConversationID,
		}
		if observation != nil {
			entry.SentUpstreamModel, entry.UpstreamResponseModel, entry.UpstreamResponseModelConflict = observation.modelsForLog()
		}
		logCtx.RequestLogStore.Record(entry)
	}
}

func nextAttemptLogID(prefix string) string {
	seq := atomic.AddUint64(&attemptLogCounter, 1)
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), seq)
}

func truncateLogMessage(message string, limit int) string {
	return utils.TruncateRunes(strings.TrimSpace(codec.RedactSensitivePlaceholdersForLog(message)), limit)
}

const (
	// 上游缓冲后一次性吐出正文时，durationMs - firstTokenMs 极短，除算会产生数万 tok/s 假象。
	minTPSGenerationMs = int64(200)
	maxReasonableTPS   = 2000.0
)

func calculateRequestTPS(outputTokens int, durationMs int64, firstTokenMs int64, isStream bool) float64 {
	if outputTokens <= 0 || durationMs <= 0 {
		return 0
	}
	generationMs := durationMs
	if isStream && firstTokenMs > 0 {
		generationMs = durationMs - firstTokenMs
		if generationMs < minTPSGenerationMs {
			return 0
		}
	} else if !isStream && durationMs < minTPSGenerationMs && outputTokens >= 50 {
		return 0
	}
	if generationMs <= 0 {
		return 0
	}
	tps := float64(outputTokens) / (float64(generationMs) / 1000.0)
	if tps > maxReasonableTPS {
		return 0
	}
	return math.Round(tps*100) / 100
}

func recordAttemptUsage(c *ProxyContext, observation *availabilityObservation, attemptID string, at time.Time, usage *types.Usage, tokens tokenusage.AttemptTokens) {
	if c == nil || c.Request == nil || observation == nil || (!observation.sent && observation.upstreamStatusCode == 0) {
		return
	}
	record := tokenusage.RecorderFrom(c.Request.Context())
	if record == nil {
		return
	}
	if usage == nil && observation.body != "" {
		usage = tokenusage.ExtractJSONUsage([]byte(observation.body))
		tokens = attemptTokens(attemptID, usage)
	}
	fact := tokenusage.Fact{AttemptID: attemptID, At: at, Protocol: observation.kind, Model: observation.model,
		Source: tokenusage.SourceUpstream}
	output := int64(tokenusage.OutputTokens(usage))
	switch {
	case usage == nil && rateLimitRejected(observation):
		// 明确的限流拒绝不属于执行后缺失用量的尝试。
		return
	case tokens.Input < 0 || output < 0 || tokens.CacheCreation < 0 || tokens.CacheRead < 0,
		tokens.Input == 0 && output == 0 && tokens.CacheCreation == 0 && tokens.CacheRead == 0:
		fact.Source = tokenusage.SourceMissing
	default:
		fact.Input, fact.Output, fact.InputTotal = tokens.Input, output, tokens.InputTotal
		fact.CacheCreation, fact.CacheRead = tokens.CacheCreation, tokens.CacheRead
		if usage.Estimated {
			fact.Source = tokenusage.SourceEstimated
		}
	}
	record(fact)
}

// attemptTokens 换算一次尝试的落盘口径；数据异常带尝试 ID 记录。
func attemptTokens(attemptID string, usage *types.Usage) tokenusage.AttemptTokens {
	tokens, err := tokenusage.AttemptNumbers(usage)
	if err != nil {
		log.Printf("[Proxy-Usage] attemptId=%s 用量数据异常: %v", attemptID, err)
	}
	return tokens
}

func rateLimitRejected(observation *availabilityObservation) bool {
	if observation.upstreamStatusCode != http.StatusTooManyRequests {
		return false
	}
	var body struct {
		Error json.RawMessage `json:"error"`
		Usage json.RawMessage `json:"usage"`
	}
	if err := json.Unmarshal([]byte(observation.body), &body); err != nil {
		return false
	}
	// 只识别标准拒绝信封；携带用量、截断或无法识别的响应仍标记缺失。
	return len(body.Error) > 0 && string(body.Error) != "null" && (len(body.Usage) == 0 || string(body.Usage) == "null")
}
