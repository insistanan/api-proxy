package proxycore

import (
	"log"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/bodyfilter"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logger"
)

// ProtocolSpec 描述一种代理协议的差异点。
// 五个协议共有的流程（读体/会话观测/渠道选择/failover/日志）由 RunProxyRequest 承担，
// 协议只需填这张表。
type ProtocolSpec struct {
	Kind    scheduler.ChannelKind
	LogName string // 日志前缀，如 "Messages" / "Chat"

	// HookPipeline 可选：请求前/请求时/请求后公共管道。请求前 Hook 会在
	// 最终上游载荷生成后、Vision 处理前后执行，既避免原文先进入图片理解层，
	// 也会检查图片理解层新生成的文本。
	HookPipeline *pipeline.Pipeline

	// AllowContentPolicyChannelFailover 仅多渠道分派生效：内容审核错误时
	// 跨渠道转移（不计入渠道故障）。单渠道保持按 Key 分类。
	AllowContentPolicyChannelFailover bool

	// PreRoute 可选：协议特有的前置路由（如 chat 的 modelcatalog 路由）。
	// 返回 true 表示请求已被处理，主流程应直接返回。
	PreRoute func(c *ProxyContext, body []byte, model string, conversationID string, startTime time.Time) bool

	// ParseRequest 解析请求体，返回本次请求的模型名、是否流式、提示词列表。
	// 解析失败时应自行写出 4xx 响应并返回 ok=false。
	ParseRequest func(c *ProxyContext, body []byte) (model string, stream bool, prompts []string, ok bool)

	// BuildUpstreamRequest 构造发往上游的 http.Request（含协议特有的请求体清洗/模型映射）。
	BuildUpstreamRequest func(c *ProxyContext, up *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error)

	// HandleSuccess 处理上游 2xx 响应（含流式与非流式分派）。
	HandleSuccess func(c *ProxyContext, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error)

	// RequestTimeoutOverride 可按原始请求覆盖普通上游请求超时。
	// 生图任务通常比对话请求耗时更长，返回 0 表示沿用 EnvConfig.RequestTimeout。
	RequestTimeoutOverride func(body []byte) time.Duration

	// HandleAllFailed 可选：所有渠道都失败时的错误响应格式。
	// 若为 nil，使用默认 HandleAllChannelsFailed（map[string]any 格式）。
	// Gemini 协议需要覆盖此选项以返回 types.GeminiError 格式。
	HandleAllFailed func(c *ProxyContext, failoverErr *FailoverError, lastError error)

	// HandleAllKeysFailed 可选：单渠道模式下所有 Key 都失败时的错误响应格式。
	// 若为 nil，使用默认 HandleAllKeysFailed（map[string]any 格式）。
	HandleAllKeysFailed func(c *ProxyContext, fuzzyMode bool, failoverErr *FailoverError, lastError error)
}

// RunProxyRequest 是一个可复用的代理请求处理主流程。
// 它实现了五个协议共有的骨架：
//
//	入口已认证 → 读 body → 解析 → 脱敏 → 会话观测 → 日志 → 指定渠道分支 → PreRoute → 多渠道/单渠道分派
//
// 协议特有的逻辑（解析、构建请求、处理响应、前置路由）通过 ProtocolSpec 注入。
func RunProxyRequest(
	c *ProxyContext,
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	channelScheduler *scheduler.ChannelScheduler,
	spec ProtocolSpec,
) {

	startTime := time.Now()
	bindCapturePolicy(c, envCfg)
	envCfg = RequestLogEnv(c, envCfg)
	c.Request = c.Request.WithContext(upstreamcontrol.WithScope(c.Request.Context()))

	// 2. 读取请求体
	requestID := BindRequestLogID(c)
	bodyBytes, err := ReadRequestBody(c, envCfg.Current().MaxRequestBodySize)
	if err != nil {
		state := newRequestLifecycle(c, nil, startTime)
		state.ErrorType, state.ErrorMessage = "request_body", truncateLogMessage(err.Error(), 500)
		finishRequestLifecycle(c, envCfg, spec.LogName, state)
		return
	}
	requestState := newRequestLifecycle(c, bodyBytes, startTime)
	defer finishRequestLifecycle(c, envCfg, spec.LogName, requestState)

	// 过滤客户端私有参数（如 _debug, _internal_id 等），保护 JSON Schema 属性定义
	if filteredBytes, modified, removed := bodyfilter.FilterPrivateParams(bodyBytes); modified {
		if envCfg.ShouldLog("debug") {
			log.Printf("[%s-BodyFilter] 过滤私有参数: %v", spec.LogName, removed)
		}
		bodyBytes = filteredBytes
	}
	RestoreRequestBody(c, bodyBytes)

	// 3. 解析请求
	model, stream, prompts, ok := spec.ParseRequest(c, bodyBytes)
	if !ok {
		requestState.ErrorType = "invalid_request"
		requestState.ErrorMessage = "请求参数或协议格式校验失败，网关已拒绝转发"
		return
	}
	// ParseRequest 若通过 RestoreRequestBody 清理了请求体（如移除空 signature），同步后续流程使用的字节切片。
	if updated, ok := upstreamreq.BodyImmutableBytes(c.Request.Body); ok {
		bodyBytes = updated
	}
	identity, transcript, imageFingerprints, err := parseConversationObservation(c, string(spec.Kind), bodyBytes)
	if err != nil {
		// Messages 客户端只认 Anthropic 错误信封，其他协议保持原有结构。
		if spec.Kind == scheduler.ChannelKindMessages {
			c.JSON(http.StatusBadRequest, ClaudeErrorBody("invalid_request_error", "无法解析会话请求: "+err.Error()))
			return
		}
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无法解析会话请求", "code": "INVALID_CONVERSATION_REQUEST"})
		return
	}
	if routeCompactionRequest(c, envCfg, cfgManager, channelScheduler, spec, bodyBytes, model, stream, startTime) {
		return
	}
	c.State.BranchKey = conversationBranchKey(identity)
	keepaliveTurn := beginCacheKeepalive(c, spec.Kind, identity, envCfg.Current().ProxyAccessKey, IsQuickTestRequest(c, bodyBytes) || compactionRequest(c).Kind == "automatic", startTime)
	defer keepaliveTurn.End()
	requestState.ClientFamily = identity.ClientFamily
	requestState.IdentitySource = identity.Source
	// 子代理请求身份用于排除复盘与群聊归属；客户端不发送时留空，按主会话处理。
	requestState.AgentID = identity.AgentID
	requestState.ParentAgentID = identity.ParentAgentID
	requestState.Model = model
	requestState.Stream = stream
	pipeline.AttachHookPipeline(c, spec.HookPipeline, pipeline.HookContext{
		RedactionScope: RedactionScope(identity, envCfg.Current().ProxyAccessKey),
		APIType:        string(spec.Kind),
		Model:          model,
		Stream:         stream,
		RequestID:      requestID,
	})
	defer pipeline.ClearAttachedSensitiveData(c)
	if err := pipeline.RunAttachedPreRequestHooks(c.Request.Context(), c, c.Request, "", string(spec.Kind)); err != nil {
		rejectPreRequestHook(c, channelScheduler, spec, identity, transcript, model, imageFingerprints, stream, err, requestState)
		return
	}
	if preparedBody, ok := pipeline.PreparedRequestBody(c.Request); ok {
		bodyBytes = preparedBody
	}
	// 未启用请求前 Hook 时正文没有被改写，复用入口已读入的字节。
	RestoreRequestBody(c, bodyBytes)
	if err := maskObservedPrompts(c, prompts); err != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": "脱敏会话观测文本失败", "code": "CONTENT_SAFETY_HOOK_ERROR"})
		return
	}

	// 4. 会话观测
	conversationID, observeErr := ObserveConversationRequest(c.Request.Context(),
		c.Services.Conversations,
		spec.Kind,
		identity,
		transcript,
		model,
		prompts,
		imageFingerprints,
		stream,
	)
	if observeErr != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": observeErr.Error(), "code": "CONVERSATION_STORE_ERROR"})
		return
	}
	bindConversationLease(c, conversationID)
	defer MarkConversationComplete(c.Services.Conversations, conversationID, spec.Kind)
	keepaliveTurn.BindConversation(conversationID)
	// 会话记录 ID 写入请求上下文，供协议回调（如 HandleSuccess）取用。
	c.State.ConversationID = conversationID
	if err := pipeline.AssignAttachedConversation(c.Request.Context(), c, conversationID); err != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": "关联内容安全记录会话失败", "code": "CONTENT_SAFETY_LOG_ERROR"})
		MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, err)
		return
	}

	// 5. 记录原始请求
	requestState.ConversationID = conversationID
	if capturePolicy(c.Request.Context(), envCfg).BodyState(false) == "" {
		requestState.PromptPreview = requestPromptPreview(spec.Kind, prompts, bodyBytes)
	}
	recordRequestLifecycle(c, envCfg, spec.LogName, logger.PhaseRequestStart, requestState)
	LogOriginalRequest(c, bodyBytes, envCfg, spec.LogName)

	dispatchProxyRequest(singleChannelRequest{
		c: c, envCfg: envCfg, cfgManager: cfgManager, channelScheduler: channelScheduler, spec: spec,
		bodyBytes: bodyBytes, model: model, stream: stream, conversationID: conversationID, startTime: startTime,
	}, requestState)
}

// rejectPreRequestHook 处理请求前 Hook 失败：先观测并关联会话，再标记失败与完成，最后写出内容安全错误并记录生命周期状态。
func rejectPreRequestHook(c *ProxyContext, channelScheduler *scheduler.ChannelScheduler, spec ProtocolSpec, identity conversation.Identity, transcript conversation.Transcript, model string, imageFingerprints []string, stream bool, hookErr error, requestState *logger.RequestLifecycle) {
	conversationID, observeErr := ObserveConversationRequest(c.Request.Context(),
		c.Services.Conversations, spec.Kind, identity, transcript, model, nil, imageFingerprints, stream,
	)
	if observeErr != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": observeErr.Error(), "code": "CONVERSATION_STORE_ERROR"})
		return
	}
	if assignErr := pipeline.AssignAttachedConversation(c.Request.Context(), c, conversationID); assignErr != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": "关联内容安全记录会话失败", "code": "CONTENT_SAFETY_LOG_ERROR"})
		MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, assignErr)
		MarkConversationComplete(c.Services.Conversations, conversationID, spec.Kind)
		return
	}
	MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, hookErr)
	MarkConversationComplete(c.Services.Conversations, conversationID, spec.Kind)
	status := handleContentSafetyPreparationError(c, spec.LogName, hookErr)
	requestState.ErrorType, requestState.ErrorMessage = "content_safety", truncateLogMessage(hookErr.Error(), 500)
	if status == http.StatusForbidden {
		requestState.Status = "blocked"
	}
}

// routeCompactionRequest 绑定 Messages/Responses 的压缩请求；返回 true 表示请求已处理（含 400 响应），主流程应直接返回。
func routeCompactionRequest(c *ProxyContext, envCfg *config.EnvConfig, cfgManager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler, spec ProtocolSpec, bodyBytes []byte, model string, stream bool, startTime time.Time) bool {
	if spec.Kind != scheduler.ChannelKindMessages && spec.Kind != scheduler.ChannelKindResponses {
		return false
	}
	compaction, err := BindCompactionRequest(c, string(spec.Kind), bodyBytes)
	if err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "INVALID_COMPACTION_REQUEST"})
		return true
	}
	if compaction.Kind == "native" {
		runIndependentCompactionRequest(c, envCfg, cfgManager, channelScheduler, spec, bodyBytes, model, stream, startTime)
		return true
	}
	return false
}

// maskObservedPrompts 原地脱敏会话观测文本，并替换日志敏感占位符。
func maskObservedPrompts(c *ProxyContext, prompts []string) error {
	for index := range prompts {
		masked, err := pipeline.MaskAttachedText(c, prompts[index])
		if err != nil {
			return err
		}
		prompts[index] = codec.RedactSensitivePlaceholdersForLog(masked)
	}
	return nil
}

// bindConversationLease 为请求上下文绑定会话租约与缓存租约。
func bindConversationLease(c *ProxyContext, conversationID string) {
	if registry := c.Services.Conversations; registry != nil {
		leaseContext := registry.WithRequestLease(c.Request.Context(), conversationID)
		c.Request = c.Request.WithContext(providers.WithCacheLease(leaseContext, conversation.RequestLeaseFrom(leaseContext).Store))
	}
}

// requestPromptPreview 生成日志用的输入摘要；提取失败只记录，不阻断请求。
func requestPromptPreview(kind scheduler.ChannelKind, prompts []string, bodyBytes []byte) string {
	var preview string
	if kind == scheduler.ChannelKindImages {
		// Images 可能使用 multipart，复用已经提取和脱敏的表单提示词。
		if len(prompts) > 0 {
			preview = prompts[0]
		}
	} else {
		var err error
		preview, err = extractLatestUserPrompt(string(kind), bodyBytes)
		if err != nil {
			log.Printf("[Request-Log] 提取调用输入摘要失败: %v", err)
		}
	}
	return logger.LogPreview(codec.RedactSensitivePlaceholdersForLog(preview), 160)
}
