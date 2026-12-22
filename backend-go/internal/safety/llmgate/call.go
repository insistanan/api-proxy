package llmgate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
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
	// maxChannelAttempts 自动模式下最多尝试的渠道数（跨 kind 聚合）。
	maxChannelAttempts = 4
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
		(errors.As(err, &attempt) && attempt.kind == upstreamreq.ErrorModelUnsupported)
}

func canRetryGlobal(err error) bool {
	if upstreamcontrol.IsLocalError(err) {
		return false
	}
	var attempt *gateAttemptError
	if !errors.As(err, &attempt) {
		return true
	}
	switch attempt.kind {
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
				status, reason := "failed", "internal_call"
				switch {
				case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
					status, reason = httpclient.ContextFailure(err, 0)
				case upstreamcontrol.IsLocalError(err):
					reason = httpclient.SendErrorType(err)
				case errors.Is(err, ErrNoAvailableChannel):
					reason = "unavailable"
				}
				store.Record(metrics.RequestLogEntry{
					UpstreamSent: new(bool),
					AttemptLog: metrics.AttemptLog{
						RequestID:    trace.RequestID,
						AttemptID:    trace.RequestID + "-unavailable",
						APIType:      trace.APIType,
						Model:        prompt.Model,
						Status:       status,
						DurationMs:   time.Since(startedAt).Milliseconds(),
						ErrorType:    reason,
						ErrorMessage: truncateBody([]byte(sensitive.RedactAuditText(err.Error()))),
					},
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

func (c *Caller) timeoutDuration() time.Duration {
	timeout := c.TimeoutSecs
	if timeout <= 0 {
		timeout = DefaultTimeoutSecs
	}
	return time.Duration(timeout) * time.Second
}
