package proxycore

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/logger"
)

// dispatchProxyRequest 依次处理指定渠道、压缩来源、会话固定渠道、PreRoute 和多/单渠道分派。
func dispatchProxyRequest(req protocolRequest, requestState *logger.RequestLifecycle) {
	c, cfgManager, channelScheduler, spec := req.c, req.cfgManager, req.channelScheduler, req.spec
	bodyBytes, model, conversationID, startTime := req.bodyBytes, req.model, req.conversationID, req.startTime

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
	if spec.Kind == scheduler.ChannelKindEmbeddings && strings.HasPrefix(model, "local/") {
		if hasRequestedChannel {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "本地模型不支持指定远程渠道"})
			return
		}
		if spec.PreRoute == nil || !spec.PreRoute(c, bodyBytes, model, conversationID, startTime) {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "本地向量服务不可用"})
		}
		return
	}
	if compactionRequest(c).Native() {
		upstream, channelIndex, err := ResolveCompactionSource(c, cfgManager, channelScheduler, spec.Kind, bodyBytes, model, conversationID)
		if err != nil {
			c.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "code": "COMPACTION_SOURCE_UNAVAILABLE"})
			return
		}
		handleSingleChannelProxy(req, upstream, channelIndex)
		return
	}
	if hasRequestedChannel {
		upstream, channelIndex, err := ResolveRequestedUpstream(cfgManager, spec.Kind, requestedChannelIndex, c.GetHeader("X-Channel-ID"))
		if err != nil {
			c.JSON(http.StatusBadRequest, map[string]any{
				"error": err.Error(),
				"code":  "INVALID_CHANNEL_INDEX",
			})
			return
		}
		handleSingleChannelProxy(req, upstream, channelIndex)
		return
	}

	fixed, err := channelScheduler.FixedChannelForRequest(c.Request.Context(), conversationID, spec.Kind)
	if err != nil {
		MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, err)
		c.JSON(http.StatusConflict, map[string]any{"error": err.Error(), "code": "CONVERSATION_ROUTE_OVERRIDE"})
		return
	}
	if fixed != nil {
		handleSingleChannelProxy(req, fixed.Upstream, fixed.ChannelIndex)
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
		handleMultiChannelProxy(req)
	} else {
		handleSingleChannelProxy(req, nil, 0)
	}
}

// protocolRequest 在安全检查后持有供路由、重试和响应处理共用的正文。
type protocolRequest struct {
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
func handleSingleChannelProxy(req protocolRequest, upstream *config.UpstreamConfig, channelIndex int) {
	c, cfgManager, channelScheduler, spec := req.c, req.cfgManager, req.channelScheduler, req.spec
	bodyBytes, model, conversationID := req.bodyBytes, req.model, req.conversationID
	// 未指定渠道时，从配置获取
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
		MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, err)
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
		if upstream.ServiceType == "responses" {
			upstream.PersistentMode = "off"
		}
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
			defer singlePermit.Release()
		}
	}

	// 无 API Key 检查
	if !upstream.HasEnabledConnections() {
		c.JSON(503, map[string]any{
			"error": "当前渠道没有启用的上游地址或API密钥",
			"code":  "NO_API_KEYS",
		})
		return
	}

	baseURLs := upstream.GetAllBaseURLs()
	urlResults := BuildDefaultURLResults(baseURLs)

	// 单渠道沿用配置序，不回写 URL 健康，内容审核错误只按 Key 分类。
	attempt := req.buildProtocolAttempt(&scheduler.SelectionResult{
		Kind: spec.Kind, Upstream: upstream, ChannelIndex: channelIndex,
	}, urlResults)
	result := attempt.TryWithModelMappingFailover()
	// 单渠道分派表示关闭故障转移或显式固定目标，容量不足也必须留在该渠道。
	if !result.Handled && isLocalAdmissionError(result.LastError) {
		local := localAdmissionResult(c, result.LastError, false)
		local.Attempted, local.Health = result.Attempted, result.Health
		result = local
	}
	recordChannelHealth(channelScheduler, spec.Kind, channelIndex, result.Health, result.Attempted, spec.LogName, singlePermit)
	if result.Handled {
		if result.SuccessKey != "" || result.Health == channelHealthSuccess {
			channelScheduler.ConsumePromotionCount(channelIndex, spec.Kind)
		} else if result.LastError != nil && !errors.Is(result.LastError, context.Canceled) {
			MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, result.LastError)
		}
		return
	}
	log.Printf("[%s-Error] 渠道 [%d] 未完成请求", spec.LogName, channelIndex)
	MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, result.LastError)
	if spec.HandleAllKeysFailed != nil {
		spec.HandleAllKeysFailed(c, cfgManager.GetFuzzyModeEnabledForProtocol(string(spec.Kind)), result.FailoverError, result.LastError)
	} else {
		HandleAllKeysFailed(c, cfgManager.GetFuzzyModeEnabledForProtocol(string(spec.Kind)), result.FailoverError, result.LastError, spec.LogName)
	}
}

// handleMultiChannelProxy 处理多渠道代理请求。
func handleMultiChannelProxy(req protocolRequest) {
	c, envCfg, cfgManager, channelScheduler, spec := req.c, req.envCfg, req.cfgManager, req.channelScheduler, req.spec
	model, conversationID := req.model, req.conversationID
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
			sortedURLResults := channelScheduler.GetSortedURLsForChannel(selection.Kind, channelIndex, baseURLs)

			attempt := req.buildProtocolAttempt(selection, sortedURLResults)
			attempt.MarkURLFailure = func(url string) { channelScheduler.MarkURLFailure(selection.Kind, channelIndex, url) }
			attempt.MarkURLSuccess = func(url string) { channelScheduler.MarkURLSuccess(selection.Kind, channelIndex, url) }
			attempt.LogContext.AllowContentPolicyChannelFailover = spec.AllowContentPolicyChannelFailover
			return attempt.TryWithModelMappingFailover()
		},
		func(selection *scheduler.SelectionResult, result UpstreamAttemptResult) {
			if selection == nil || selection.Upstream == nil {
				return
			}
			if result.LastError != nil && !errors.Is(result.LastError, context.Canceled) {
				MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, result.LastError)
			}
		},
		func(ctx *ProxyContext, failoverErr *FailoverError, lastError error) {
			if isLocalAdmissionError(lastError) {
				localAdmissionResult(ctx, lastError, false)
				return
			}
			MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, lastError)
			if spec.HandleAllFailed != nil {
				spec.HandleAllFailed(ctx, failoverErr, lastError)
			} else {
				HandleAllChannelsFailed(ctx, cfgManager.GetFuzzyModeEnabledForProtocol(string(spec.Kind)), failoverErr, lastError, spec.LogName)
			}
		},
	)
}
