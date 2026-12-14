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
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
)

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
		handleSingleChannelProxy(singleReq, upstream, channelIndex)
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
		handleSingleChannelProxy(singleReq, upstream, channelIndex)
		return
	}

	fixed, err := channelScheduler.FixedChannelForRequest(c.Request.Context(), conversationID, spec.Kind)
	if err != nil {
		MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, err)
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
	// 单渠道分派表示关闭故障转移或显式固定目标，容量不足也必须留在该渠道。
	if !result.Handled && isLocalAdmissionError(result.LastError) {
		result = localAdmissionResult(c, result.LastError, false)
	}
	if result.Handled {
		if result.SuccessKey != "" || result.Health == channelHealthSuccess {
			channelScheduler.ConsumePromotionCount(channelIndex, spec.Kind)
		} else if result.LastError != nil && !errors.Is(result.LastError, context.Canceled) {
			MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, result.LastError)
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
	MarkConversationFailure(c.Services.Conversations, conversationID, spec.Kind, result.LastError)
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
