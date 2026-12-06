package proxycore

import (
	"context"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/bodyfilter"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logger"
	"log"
	"net/http"
	"strings"
	"time"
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
	defer trackProxyRequestMemory(spec.Kind, len(bodyBytes))()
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
	// 两种支持伪装的入口都提供完整开关，转换器按实际目标选择身份。
	if spec.Kind == scheduler.ChannelKindMessages || spec.Kind == scheduler.ChannelKindResponses {
		c.State.ClaudeCodeDisguise = cfgManager.GetClaudeCodeDisguiseEnabled()
		c.State.CodexDisguise = cfgManager.GetCodexDisguiseEnabled()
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
	keepaliveTurn := beginCacheKeepalive(c, channelScheduler, spec.Kind, identity, envCfg.Current().ProxyAccessKey, IsQuickTestRequest(c, bodyBytes) || compactionRequest(c).Kind == "automatic", startTime)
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
		channelScheduler,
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
	bindConversationLease(c, channelScheduler, conversationID)
	defer MarkConversationComplete(channelScheduler, conversationID, spec.Kind)
	keepaliveTurn.BindConversation(conversationID)
	// 会话记录 ID 写入请求上下文，供协议回调（如 HandleSuccess）取用。
	c.State.ConversationID = conversationID
	if err := pipeline.AssignAttachedConversation(c.Request.Context(), c, conversationID); err != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": "关联内容安全记录会话失败", "code": "CONTENT_SAFETY_LOG_ERROR"})
		MarkConversationFailure(channelScheduler, conversationID, spec.Kind, err)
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
		channelScheduler, spec.Kind, identity, transcript, model, nil, imageFingerprints, stream,
	)
	if observeErr != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": observeErr.Error(), "code": "CONVERSATION_STORE_ERROR"})
		return
	}
	if assignErr := pipeline.AssignAttachedConversation(c.Request.Context(), c, conversationID); assignErr != nil {
		c.JSON(http.StatusInternalServerError, map[string]any{"error": "关联内容安全记录会话失败", "code": "CONTENT_SAFETY_LOG_ERROR"})
		MarkConversationFailure(channelScheduler, conversationID, spec.Kind, assignErr)
		MarkConversationComplete(channelScheduler, conversationID, spec.Kind)
		return
	}
	MarkConversationFailure(channelScheduler, conversationID, spec.Kind, hookErr)
	MarkConversationComplete(channelScheduler, conversationID, spec.Kind)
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
func bindConversationLease(c *ProxyContext, channelScheduler *scheduler.ChannelScheduler, conversationID string) {
	if channelScheduler == nil {
		return
	}
	if registry := channelScheduler.GetConversationRegistry(); registry != nil {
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

// dispatchProxyRequest 依次处理指定渠道、压缩来源、会话固定渠道、PreRoute 和多/单渠道分派。
func dispatchProxyRequest(singleReq singleChannelRequest, requestState *logger.RequestLifecycle) {
	c, envCfg, cfgManager, channelScheduler, spec := singleReq.c, singleReq.envCfg, singleReq.cfgManager, singleReq.channelScheduler, singleReq.spec
	bodyBytes, model, stream, conversationID, startTime := singleReq.bodyBytes, singleReq.model, singleReq.stream, singleReq.conversationID, singleReq.startTime

	// 6. 指定渠道分支
	requestedChannelIndex, hasRequestedChannel, err := ExtractRequestedChannelIndex(bodyBytes)
	if err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{
			"error": err.Error(),
			"code":  "INVALID_CHANNEL_INDEX",
		})
		return
	}
	var explicitIndex *int
	if hasRequestedChannel {
		explicitIndex = &requestedChannelIndex
	}
	if err := cfgManager.ValidateFreeRequest(string(spec.Kind), model, explicitIndex); err != nil {
		requestState.ErrorType, requestState.ErrorMessage = "route_validation", truncateLogMessage(err.Error(), 500)
		c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "FREE_CHANNEL_ROUTE"})
		return
	}
	if compactionRequest(c).Native() {
		upstream, channelIndex, err := ResolveCompactionSource(c, cfgManager, channelScheduler, spec.Kind, bodyBytes, model, conversationID)
		if err != nil {
			c.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "code": "COMPACTION_SOURCE_UNAVAILABLE"})
			return
		}
		handleSingleChannelProxy(singleReq, upstream, channelIndex)
		return
	}
	if hasRequestedChannel {
		upstream, channelIndex, err := ResolveRequestedUpstream(cfgManager, spec.Kind, requestedChannelIndex)
		if err != nil {
			c.JSON(http.StatusBadRequest, map[string]any{
				"error": err.Error(),
				"code":  "INVALID_CHANNEL_INDEX",
			})
			return
		}
		handleSingleChannelProxy(singleReq, upstream, channelIndex)
		return
	}

	fixed, err := channelScheduler.FixedChannelForRequest(c.Request.Context(), conversationID, spec.Kind)
	if err != nil {
		MarkConversationFailure(channelScheduler, conversationID, spec.Kind, err)
		c.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "code": "CONVERSATION_ROUTE_OVERRIDE"})
		return
	}
	if fixed != nil {
		handleSingleChannelProxy(singleReq, fixed.Upstream, fixed.ChannelIndex)
		return
	}

	// 7. PreRoute（协议特有前置路由，如 chat 的 modelcatalog 路由）
	if spec.PreRoute != nil && !config.IsFreeModel(model) {
		if spec.PreRoute(c, bodyBytes, model, conversationID, startTime) {
			return
		}
	}

	// 8. 多渠道/单渠道分派
	if cfgManager.GetFuzzyModeEnabledForProtocol(string(spec.Kind)) && channelScheduler.GetActiveChannelCountForModel(spec.Kind, model) > 1 {
		handleMultiChannelProxy(c, envCfg, cfgManager, channelScheduler, spec, bodyBytes, model, stream, conversationID, startTime)
	} else {
		handleSingleChannelProxy(singleReq, nil, 0)
	}
}

// buildProtocolAttempt 构造五协议共享的 UpstreamAttempt 骨架：公共字段与
// 五个协议级闭包（NextAPIKey/BuildRequest/DeprioritizeKey/HandleSuccess/
// LogContext）只写一份，调用方只补差异点。差异经参数表达：
//   - urlResults：单渠道为配置序（BuildDefaultURLResults），多渠道按 URL 健康排序
//   - channelKind：实际渠道所属协议，用于指标、渠道日志与密钥管理；协议转换仍由入口 spec 负责
//   - markURL：多渠道需回写 URL 健康状态（MarkURLFailure/Success），
//     单渠道不参与 URL 健康统计，传 nil 即省略
//   - allowContentPolicyChannelFailover：内容审核错误跨渠道转移开关；
//     仅多渠道分派传入 spec.AllowContentPolicyChannelFailover，单渠道恒为 false
func buildProtocolAttempt(
	c *ProxyContext,
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	channelScheduler *scheduler.ChannelScheduler,
	spec ProtocolSpec,
	bodyBytes []byte,
	model string,
	stream bool,
	conversationID string,
	upstream *config.UpstreamConfig,
	channelIndex int,
	startTime time.Time,
	urlResults []urlhealth.Candidate,
	channelKind scheduler.ChannelKind,
	markURLFailure func(url string),
	markURLSuccess func(url string),
	allowContentPolicyChannelFailover bool,
) UpstreamAttempt {
	attempt := NewUpstreamAttempt(
		c, envCfg, cfgManager, channelScheduler,
		channelKind, spec.LogName, upstream, model, bodyBytes, stream,
		channelIndex, conversationID,
	)
	attempt.URLResults = urlResults
	attempt.NextAPIKey = func(up *config.UpstreamConfig, failedKeys map[string]bool) (string, error) {
		return cfgManager.GetNextAPIKey(up, failedKeys, spec.LogName)
	}
	attempt.BuildRequest = func(c *ProxyContext, upstreamCopy *config.UpstreamConfig, apiKey string) (*http.Request, error) {
		return spec.BuildUpstreamRequest(c, upstreamCopy, apiKey, bodyBytes)
	}
	if spec.RequestTimeoutOverride != nil {
		if timeout := spec.RequestTimeoutOverride(bodyBytes); timeout > 0 {
			attempt.RequestTimeoutOverride = timeout
		}
	}
	attempt.DeprioritizeKey = func(apiKey string) {
		if upstream.BuiltinProvider != "" {
			return
		}
		if err := cfgManager.MoveAPIKeyToBottomForKind(string(channelKind), channelIndex, apiKey); err != nil {
			log.Printf("[%s-Key] 警告: 密钥降级失败: %v", spec.LogName, err)
		}
	}
	attempt.MarkURLFailure, attempt.MarkURLSuccess = markURLFailure, markURLSuccess
	attempt.LogContext.AllowContentPolicyChannelFailover = allowContentPolicyChannelFailover
	attempt.HandleSuccess = func(c *ProxyContext, resp *http.Response, upstreamCopy *config.UpstreamConfig, apiKey string) (*types.Usage, error) {
		return spec.HandleSuccess(c, resp, upstreamCopy, apiKey, bodyBytes, startTime)
	}
	return attempt
}

// singleChannelRequest 是单渠道分派各入口共用的请求上下文。
type singleChannelRequest struct {
	c                *ProxyContext
	envCfg           *config.EnvConfig
	cfgManager       *config.ConfigManager
	channelScheduler *scheduler.ChannelScheduler
	spec             ProtocolSpec
	bodyBytes        []byte
	model            string
	stream           bool
	conversationID   string
	startTime        time.Time
}

// handleSingleChannelProxy 处理单渠道代理请求。
// 当 upstream 为 nil 时，从配置中获取当前可用渠道。
func handleSingleChannelProxy(req singleChannelRequest, upstream *config.UpstreamConfig, channelIndex int) {
	c, envCfg, cfgManager, channelScheduler, spec := req.c, req.envCfg, req.cfgManager, req.channelScheduler, req.spec
	bodyBytes, model, stream, conversationID, startTime := req.bodyBytes, req.model, req.stream, req.conversationID, req.startTime
	// 未指定渠道时，从配置获取
	allowCapacityFailover := upstream == nil
	if upstream == nil {
		var err error
		upstream, channelIndex, err = cfgManager.GetCurrentUpstreamWithIndexForModelForKind(string(spec.Kind), model)
		if err != nil {
			c.JSON(503, map[string]any{
				"error": err.Error(),
				"code":  "NO_UPSTREAM",
			})
			return
		}
	}

	if err := channelScheduler.ValidateFixedChannel(c.Request.Context(), conversationID, spec.Kind, upstream.ID); err != nil {
		MarkConversationFailure(channelScheduler, conversationID, spec.Kind, err)
		c.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "code": "CONVERSATION_ROUTE_OVERRIDE"})
		return
	}
	if err := cfgManager.ValidateFreeRequest(string(spec.Kind), model, &channelIndex); err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "FREE_CHANNEL_ROUTE"})
		return
	}

	// 快捷测试跳过模型重定向，直接使用用户指定的请求模型
	isQuickTest := IsQuickTestRequest(c, bodyBytes) && upstream.BuiltinProvider == ""
	if isQuickTest {
		upstream = upstream.Clone()
		upstream.ModelMapping = nil
		upstream.DefaultModel = ""
		// 快捷测试显式选择思考档位；不让渠道固定策略覆盖管理端本次实验。
		effort := strings.TrimSpace(c.GetHeader("X-Proxy-Test-Effort"))
		if effort == "" {
			effort = "auto"
		}
		upstream.ReasoningEffort = effort
	}

	// 渠道级熔断检查（internal/orchestration/circuit）：非快捷测试且已熔断（Open）时直接拦截并返回 503 CIRCUIT_OPEN。
	// 快捷测试跳过熔断拦截，允许管理端手动探测或快速测试已熔断的渠道——
	// 也不占用半开探测名额，不挤占其他请求的探测许可。
	// 非快捷测试经 CircuitAllow 正式占用：可能取得探测名额（封装为许可句柄，
	// 绑定取得时状态代次），渠道结束时统一记账释放。
	var singlePermit *scheduler.ChannelPermit
	if !isQuickTest {
		circuitResult := channelScheduler.CircuitAllow(spec.Kind, channelIndex, upstream.Name)
		if !circuitResult.Allowed {
			cooldown := 0
			if manager := channelScheduler.CircuitManager(); manager != nil && channelIndex >= 0 {
				cooldown = manager.SnapshotEntry(string(spec.Kind), channelIndex).CooldownRemainingSec
			}
			c.JSON(http.StatusServiceUnavailable, map[string]any{
				"error": fmt.Sprintf("当前渠道 [%d] %s 处于熔断保护状态 (冷却剩余 %d 秒)，请稍后重试或切换渠道", channelIndex, upstream.Name, cooldown),
				"code":  "CIRCUIT_OPEN",
			})
			return
		}
		if circuitResult.Probe {
			singlePermit = channelScheduler.NewCircuitProbePermit(spec.Kind, channelIndex, circuitResult.Generation)
			// 渠道结束必经许可收尾（含提前返回路径）。
			defer func() {
				singlePermit.Release()
			}()
		}
	}

	// 无 API Key 检查
	if !upstream.HasEnabledConnections() {
		// 本地配置问题：中性归还探测名额（不按渠道失败记账）。
		if singlePermit != nil {
			singlePermit.RecordHealthNeutral()
		}
		c.JSON(503, map[string]any{
			"error": "当前渠道没有启用的上游地址或API密钥",
			"code":  "NO_API_KEYS",
		})
		return
	}

	baseURLs := upstream.GetAllBaseURLs()
	urlResults := BuildDefaultURLResults(baseURLs)

	// 单渠道：URL 用配置序，不参与 URL 健康统计（markURL 传 nil），
	// 密钥降级按本协议渠道池写；内容审核跨渠道转移不生效（保持按 Key 分类语义）。
	attempt := buildProtocolAttempt(c, envCfg, cfgManager, channelScheduler, spec, bodyBytes, model, stream, conversationID, upstream, channelIndex, startTime, urlResults, spec.Kind, nil, nil, false)
	attempt.Permit = singlePermit
	result := attempt.TryWithModelMappingFailover()
	if !result.Handled && !result.AbortFailover && errors.Is(result.LastError, scheduler.ErrBranchCapacity) && allowCapacityFailover &&
		channelScheduler.GetActiveChannelCountForModel(spec.Kind, model) > 1 {
		// 自动选渠的额度不足可跳过；显式指定渠道和会话路由约束仍由各自入口守住。
		recordChannelHealth(channelScheduler, spec.Kind, channelIndex, channelHealthNeutral, false, spec.LogName, singlePermit)
		if singlePermit != nil {
			singlePermit.Release()
		}
		handleMultiChannelProxy(c, envCfg, cfgManager, channelScheduler, spec, bodyBytes, model, stream, conversationID, startTime, channelIndex)
		return
	}
	if !result.Handled && isLocalAdmissionError(result.LastError) {
		result = localAdmissionResult(c, result.LastError, false)
	}
	if result.Handled {
		if result.SuccessKey != "" || result.Health == channelHealthSuccess {
			channelScheduler.ConsumePromotionCount(channelIndex, spec.Kind)
		} else if result.LastError != nil && !errors.Is(result.LastError, context.Canceled) {
			MarkConversationFailure(channelScheduler, conversationID, spec.Kind, result.LastError)
		}
		// 渠道级熔断记账：经许可句柄带代次记账。
		recordChannelHealth(channelScheduler, spec.Kind, channelIndex, result.Health, true, spec.LogName, singlePermit)
		return
	}

	// 渠道整体失败（可重试错误耗尽候选）：按映射路径给出的健康结论记账。
	// 单渠道的映射目标可能被转交给其他渠道，此时源渠道结论为中性（见 mappingSourceHealth）；
	// Unset 仅在无尝试结论时出现，保持原先按失败记账的语义。
	singleHealth := result.Health
	if singleHealth == channelHealthUnset {
		singleHealth = channelHealthFailure
	}
	recordChannelHealth(channelScheduler, spec.Kind, channelIndex, singleHealth, true, spec.LogName, singlePermit)
	log.Printf("[%s-Error] 所有API密钥都失败了", spec.LogName)
	MarkConversationFailure(channelScheduler, conversationID, spec.Kind, result.LastError)
	if spec.HandleAllKeysFailed != nil {
		spec.HandleAllKeysFailed(c, cfgManager.GetFuzzyModeEnabledForProtocol(string(spec.Kind)), result.FailoverError, result.LastError)
	} else {
		HandleAllKeysFailed(c, cfgManager.GetFuzzyModeEnabledForProtocol(string(spec.Kind)), result.FailoverError, result.LastError, spec.LogName)
	}
}

// handleMultiChannelProxy 处理多渠道代理请求。
func handleMultiChannelProxy(
	c *ProxyContext,
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	channelScheduler *scheduler.ChannelScheduler,
	spec ProtocolSpec,
	bodyBytes []byte,
	model string,
	stream bool,
	conversationID string,
	startTime time.Time,
	capacitySkipped ...int,
) {
	HandleMultiChannelFailover(
		c,
		envCfg,
		channelScheduler,
		spec.Kind,
		spec.LogName,
		conversationID,
		model,
		cfgManager.GetFuzzyModeEnabledForProtocol(string(spec.Kind)),
		func(selection *scheduler.SelectionResult) UpstreamAttemptResult {
			upstream := selection.Upstream
			channelIndex := selection.ChannelIndex

			if upstream == nil {
				return UpstreamAttemptResult{}
			}
			if err := cfgManager.ValidateFreeRequest(string(spec.Kind), model, &channelIndex); err != nil {
				c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error(), "code": "FREE_CHANNEL_ROUTE"})
				return UpstreamAttemptResult{Handled: true, Health: channelHealthNeutral, LastError: err}
			}

			baseURLs := upstream.GetAllBaseURLs()
			sortedURLResults := channelScheduler.GetSortedURLsForChannel(spec.Kind, channelIndex, baseURLs)

			// 多渠道：URL 按健康状态排序并回写结果；密钥降级按实际 kind 写池。
			// 内容审核跨渠道转移按 spec 开关生效；选渠许可传入 attempt，
			// 供发送层"未发出即失败"路径中性归还探测名额。
			attempt := buildProtocolAttempt(c, envCfg, cfgManager, channelScheduler, spec, bodyBytes, model, stream, conversationID, upstream, channelIndex, startTime, sortedURLResults, spec.Kind,
				func(url string) { channelScheduler.MarkURLFailure(spec.Kind, channelIndex, url) },
				func(url string) { channelScheduler.MarkURLSuccess(spec.Kind, channelIndex, url) },
				spec.AllowContentPolicyChannelFailover,
			)
			attempt.Permit = selection.Permit
			result := attempt.TryWithModelMappingFailover()

			result.Attempted = !errors.Is(result.LastError, scheduler.ErrBranchCapacity)
			return result
		},
		func(selection *scheduler.SelectionResult, result UpstreamAttemptResult) {
			if selection == nil || selection.Upstream == nil {
				return
			}
			if result.LastError != nil && !errors.Is(result.LastError, context.Canceled) {
				MarkConversationFailure(channelScheduler, conversationID, spec.Kind, result.LastError)
			}
		},
		func(ctx *ProxyContext, failoverErr *FailoverError, lastError error) {
			if isLocalAdmissionError(lastError) {
				localAdmissionResult(ctx, lastError, false)
				return
			}
			MarkConversationFailure(channelScheduler, conversationID, spec.Kind, lastError)
			if spec.HandleAllFailed != nil {
				spec.HandleAllFailed(ctx, failoverErr, lastError)
			} else {
				HandleAllChannelsFailed(ctx, cfgManager.GetFuzzyModeEnabledForProtocol(string(spec.Kind)), failoverErr, lastError, spec.LogName)
			}
		},
		capacitySkipped...,
	)
}
