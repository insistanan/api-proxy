// Package messages 提供 Claude Messages API 的处理器
package messages

import (
	"bytes"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/api/common"
	messagestreams "insistanan/api-proxy/internal/api/streams/messages"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// Handler Messages API 代理处理器
// 支持多渠道调度：当配置多个渠道时自动启用
// Handler Messages API 代理处理器。
// 使用通用 RunProxyRequest 骨架，通过 ProtocolSpec 注入协议特有逻辑。
func Handler(
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	channelScheduler *scheduler.ChannelScheduler,
	contentSafetyPipelines ...*pipeline.Pipeline,
) gin.HandlerFunc {
	contentSafetyPipeline := pipeline.ResolveContentSafetyPipeline(cfgManager, contentSafetyPipelines...)
	spec := proxycore.ProtocolSpec{
		Kind:         scheduler.ChannelKindMessages,
		LogName:      "Messages",
		HookPipeline: contentSafetyPipeline,
		PrepareBody: func(body []byte) []byte {
			if sanitized, modified := proxycore.RemoveEmptySignatures(body, envCfg.Current().EnableRequestLogs, "Messages"); modified {
				return sanitized
			}
			return body
		},
		ParseRequest: func(c *proxycore.ProxyContext, body []byte) (string, bool, []string, bool) {
			var claudeReq types.ClaudeRequest
			if len(body) > 0 {
				if err := json.Unmarshal(body, &claudeReq); err != nil {
					c.JSON(http.StatusBadRequest, proxycore.ClaudeErrorBody("invalid_request_error", "无法解析会话请求: "+err.Error()))
					return "", false, nil, false
				}
			}
			prompts := proxycore.ExtractPromptsFromClaude(claudeReq.Messages)
			return claudeReq.Model, claudeReq.Stream, prompts, true
		},
		PreRoute: nil,
		BuildUpstreamRequest: func(core *proxycore.ProxyContext, up *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
			c := common.HTTPContext(core)
			provider := providers.GetProvider(up.ServiceType)
			if provider == nil {
				return nil, fmt.Errorf("unsupported service type: %s", up.ServiceType)
			}
			// Messages->Responses 的 Provider 在构造请求时会保存本次请求的
			// conversation、模型和 previous_response_id 链状态。成功处理阶段
			// 必须复用同一个实例；重新 GetProvider 会丢失这些字段，导致链
			// 无法登记，后续请求只能重复发送完整历史。
			common.RequestState(c).Provider = provider
			req, err := common.ConvertToProviderRequest(c, provider, up, apiKey)
			return req, err
		},
		HandleSuccess: func(core *proxycore.ProxyContext, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error) {
			c := common.HTTPContext(core)
			provider := common.RequestState(c).Provider
			if provider == nil {
				return nil, fmt.Errorf("Messages 请求缺少已构建的 Provider")
			}
			// 成功回调只需要改写后的模型与流式标志，避免整包反序列化请求历史和工具定义。
			var deliveryModel string
			var deliveryStream bool
			trimmed := bytes.TrimLeft(body, " \t\r\n")
			if len(trimmed) > 0 && trimmed[0] == '{' && gjson.ValidBytes(body) {
				deliveryModel = gjson.GetBytes(body, "model").String()
				deliveryStream = gjson.GetBytes(body, "stream").Bool()
			} else {
				var delivery struct {
					Model  string `json:"model"`
					Stream bool   `json:"stream"`
				}
				if err := json.Unmarshal(body, &delivery); err != nil {
					return nil, fmt.Errorf("解析 Messages 交付参数失败: %w", err)
				}
				deliveryModel = delivery.Model
				deliveryStream = delivery.Stream
			}
			if deliveryStream {
				return messagestreams.HandleStreamResponse(c, resp, provider, envCfg, startTime, up, body, deliveryModel)
			}
			return handleNormalResponse(c, resp, provider, envCfg, startTime, body, up, apiKey)
		},
	}
	return func(c *gin.Context) {
		common.RunProxyRequest(c, envCfg, cfgManager, channelScheduler, spec)
	}
}

func handleNormalResponse(
	c *gin.Context,
	resp *http.Response,
	provider providers.Provider,
	envCfg *config.EnvConfig,
	startTime time.Time,
	requestBody []byte,
	upstream *config.UpstreamConfig,
	apiKey string,
) (*types.Usage, error) {
	envCfg = common.RequestLogEnv(c, envCfg)
	defer resp.Body.Close()

	bodyBytes, err := common.ReadProxyJSON(c, resp, envCfg, startTime, "Messages")
	if err != nil {
		return nil, err
	}

	providerResp := &types.ProviderResponse{
		StatusCode: resp.StatusCode,
		Headers:    resp.Header,
		Body:       bodyBytes,
		Stream:     false,
	}
	if contract.IsClaudeOnDemandCompaction(requestBody) {
		if err := contract.ValidateClaudeCompactionResponse(bodyBytes); err != nil {
			return tokenusage.ExtractJSONUsage(bodyBytes), err
		}
	}

	claudeResp, err := provider.ConvertToClaudeResponse(providerResp)
	if err != nil {
		return nil, fmt.Errorf("转换上游响应失败: %w", err)
	}
	// 思考缓存限定同一会话、渠道和模型；跨渠道续接依赖客户端回传原文。
	// 只需要 model，不再整份反序列化请求历史和工具定义。
	cacheModel := gjson.GetBytes(requestBody, "model").String()
	if err := providers.CacheClaudeResponseReasoning(c.Request.Context(), claudeResp, providers.ReasoningCacheScope(
		common.ProxyContext(c).State.ConversationID, upstream, cacheModel,
	)); err != nil {
		return claudeResp.Usage, err
	}

	// Token 补全逻辑
	// 先保存上游 usage 快照；客户端副本后续会做错报校正，不能反向
	// 污染计费、熔断与性能画像。
	var metricsUsage *types.Usage
	if claudeResp.Usage != nil {
		metricsUsage = tokenusage.BillingUsage(claudeResp.Usage)
	}
	preserveCompactionUsage := tokenusage.PreserveCompactionUsage(requestBody) ||
		claudeResp.Usage != nil && len(claudeResp.Usage.Iterations) > 0
	var (
		estimatedTokens    int
		hasOpaqueMedia     bool
		tokenAnalysisReady bool
	)
	analyzeRequest := func() (int, bool) {
		if !tokenAnalysisReady {
			estimatedTokens, hasOpaqueMedia = tokenusage.AnalyzeRequestTokens(requestBody)
			tokenAnalysisReady = true
		}
		return estimatedTokens, hasOpaqueMedia
	}
	enableResponseLogs := envCfg.Current().EnableResponseLogs
	usageRewrite := patchClaudeUsageWithEstimate(claudeResp, func() int {
		tokens, _ := analyzeRequest()
		return tokens
	}, preserveCompactionUsage, enableResponseLogs)

	// 仅在启用响应日志时监听客户端断开，避免常规非流式请求额外起 goroutine 和 channel。
	var responded chan struct{}
	if enableResponseLogs {
		responded = make(chan struct{})
		ctx := c.Request.Context()
		statusCode := resp.StatusCode
		go func() {
			<-ctx.Done()
			select {
			case <-responded:
				// 响应已写出，正常结束
			default:
				responseTime := time.Since(startTime).Milliseconds()
				log.Printf("[Messages-Timing] 响应中断: %dms, 状态: %d", responseTime, statusCode)
			}
		}()
	}

	// 客户端与内部指标使用不同副本。正常 Anthropic usage 必须完整保留缓存创建和读取量，
	// 客户端会按 input + cache_read + cache_creation 计算上下文规模；TTL 字段只是创建量明细。
	clientResp := *claudeResp
	if claudeResp.Usage != nil {
		clientUsage := *claudeResp.Usage
		// 上游 usage 合理性校验（同流式出口 sanityCheckMessageStreamInputTokens）：
		// messages+claude 上游是全代理唯一完全不校验、原样透传的路径，实测中转渠道会
		// 双向错报（448KB 报 26032 / 压缩后 24KB 报 209736），客户端据此误判压缩时机。
		// 只改客户端副本；上方 claudeResp.Usage 原件继续供指标与请求日志使用。
		if !preserveCompactionUsage {
			tokens, hasOpaque := analyzeRequest()
			if correction, need := tokenusage.SanityCheckedAnthropicUsageWithOpaque(
				hasOpaque,
				tokens,
				claudeResp.Usage.InputTokens,
				claudeResp.Usage.CacheReadInputTokens,
				claudeResp.Usage.CacheCreationInputTokens,
				claudeResp.Usage.CacheCreation5mInputTokens,
				claudeResp.Usage.CacheCreation1hInputTokens,
			); need {
				if enableResponseLogs {
					log.Printf("[Messages-Token] 上游 usage 错报校正: input_tokens=%d->%d, clear_cache=%v（本地估算，仅改下发值）",
						claudeResp.Usage.InputTokens, correction.InputTokens, correction.ClearCache)
				}
				clientUsage.InputTokens = correction.InputTokens
				if correction.ClearCache {
					usageRewrite.clearCache = true
					clientUsage.CacheReadInputTokens = 0
					clientUsage.CacheCreationInputTokens = 0
					clientUsage.CacheCreation5mInputTokens = 0
					clientUsage.CacheCreation1hInputTokens = 0
					clientUsage.CacheTTL = ""
				}
				usageRewrite.patchInput = true
			}
		}
		clientResp.Usage = &clientUsage
	}
	var clientBody []byte
	if upstream != nil && upstream.ServiceType == "claude" {
		// 只有 Claude→Claude 能做服务端 auto mode。未知字段（含 safeguard_results）
		// 和 tool_use.id 必须留下；usage 只在估算、虚假值补全或错报校正时改对应字段。
		// openai/gemini/responses 上游仍走结构体转换，原始 JSON 不是 Messages 响应。
		clientBody, err = claudePassthroughBody(bodyBytes, clientResp.Usage, usageRewrite)
		if err != nil {
			return nil, err
		}
	} else {
		clientBody, err = codec.MarshalJSONNoEscape(&clientResp)
		if err != nil {
			return nil, fmt.Errorf("序列化 Messages 响应失败: %w", err)
		}
	}
	clientBody, err = pipeline.RunAttachedPostResponseHooks(c.Request.Context(), common.SafetyContext(c), clientBody)
	if err != nil {
		return nil, err
	}

	writeErr := common.WriteUpstreamJSON(c, resp, http.StatusOK, clientBody)
	if responded != nil {
		close(responded) // 响应已写出，解除断连监听 goroutine 的等待条件
	}
	if writeErr != nil {
		return metricsUsage, writeErr
	}

	if enableResponseLogs {
		responseTime := time.Since(startTime).Milliseconds()
		log.Printf("[Messages-Timing] 响应发送完成: %dms, 状态: %d", responseTime, resp.StatusCode)
	}

	return metricsUsage, nil
}

// patchClaudeUsage 在上游缺失 usage 时本地估算，在 usage 为虚假值（<=1）时补全，
// 返回客户端响应需要改写的字段。压缩请求保留上游 usage 原样。
func patchClaudeUsage(claudeResp *types.ClaudeResponse, requestBody []byte, preserveCompactionUsage bool, logEnabled bool) claudeUsageRewrite {
	return patchClaudeUsageWithEstimate(claudeResp, func() int {
		return tokenusage.EstimateRequestTokens(requestBody)
	}, preserveCompactionUsage, logEnabled)
}

func patchClaudeUsageWithEstimate(claudeResp *types.ClaudeResponse, estimateInput func() int, preserveCompactionUsage bool, logEnabled bool) claudeUsageRewrite {
	var usageRewrite claudeUsageRewrite
	if preserveCompactionUsage {
		return usageRewrite
	}
	if claudeResp.Usage == nil {
		estimatedInput := tokenusage.SafeEstimatedInputTokens(estimateInput())
		estimatedOutput := tokenusage.EstimateResponseTokens(claudeResp.Content)
		claudeResp.Usage = &types.Usage{
			InputTokens:  estimatedInput,
			OutputTokens: estimatedOutput,
		}
		usageRewrite.injectUsage = true
		if logEnabled {
			log.Printf("[Messages-Token] 上游无Usage, 本地估算: input=%d, output=%d", estimatedInput, estimatedOutput)
		}
		return usageRewrite
	}

	originalInput := claudeResp.Usage.InputTokens
	originalOutput := claudeResp.Usage.OutputTokens
	patched := false

	hasCacheTokens := tokenusage.AnthropicCachedInputTokens(
		claudeResp.Usage.CacheReadInputTokens,
		claudeResp.Usage.CacheCreationInputTokens,
		claudeResp.Usage.CacheCreation5mInputTokens,
		claudeResp.Usage.CacheCreation1hInputTokens,
	) > 0

	if claudeResp.Usage.InputTokens <= 1 && !hasCacheTokens {
		claudeResp.Usage.InputTokens = tokenusage.SafeEstimatedInputTokens(estimateInput())
		patched = true
		usageRewrite.patchInput = true
	}
	if claudeResp.Usage.OutputTokens <= 1 {
		claudeResp.Usage.OutputTokens = tokenusage.EstimateResponseTokens(claudeResp.Content)
		patched = true
		usageRewrite.patchOutput = true
	}
	if logEnabled {
		if patched {
			log.Printf("[Messages-Token] 虚假值补全: InputTokens=%d->%d, OutputTokens=%d->%d",
				originalInput, claudeResp.Usage.InputTokens, originalOutput, claudeResp.Usage.OutputTokens)
		}
		log.Printf("[Messages-Token] InputTokens=%d, OutputTokens=%d, CacheCreationInputTokens=%d, CacheReadInputTokens=%d, CacheCreation5m=%d, CacheCreation1h=%d, CacheTTL=%s",
			claudeResp.Usage.InputTokens, claudeResp.Usage.OutputTokens,
			claudeResp.Usage.CacheCreationInputTokens, claudeResp.Usage.CacheReadInputTokens,
			claudeResp.Usage.CacheCreation5mInputTokens, claudeResp.Usage.CacheCreation1hInputTokens,
			claudeResp.Usage.CacheTTL)
	}
	return usageRewrite
}

// CountTokensHandler 处理 /v1/messages/count_tokens 请求
func CountTokensHandler(envCfg *config.EnvConfig, cfgManager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler) gin.HandlerFunc {
	return func(c *gin.Context) {
		middleware.ProxyAuthMiddleware(envCfg)(c)
		if c.IsAborted() {
			return
		}

		// 使用统一的请求体读取函数，应用大小限制
		bodyBytes, err := common.ReadRequestBody(c, envCfg.Current().MaxRequestBodySize)
		if err != nil {
			// ReadRequestBody 已经返回了错误响应
			return
		}

		var model string
		trimmed := bytes.TrimSpace(bodyBytes)
		if len(trimmed) > 0 && (trimmed[0] == '{' || bytes.Equal(trimmed, []byte("null"))) && gjson.ValidBytes(bodyBytes) {
			if trimmed[0] == '{' {
				modelRes := gjson.GetBytes(bodyBytes, "model")
				if modelRes.Exists() && modelRes.Type != gjson.String && modelRes.Type != gjson.Null {
					c.JSON(400, gin.H{"error": "Invalid JSON"})
					return
				}
				model = modelRes.Str
			}
		} else {
			c.JSON(400, gin.H{"error": "Invalid JSON"})
			return
		}

		inputTokens := tokenusage.EstimateRequestTokens(bodyBytes)

		c.JSON(200, gin.H{
			"input_tokens": inputTokens,
		})

		if envCfg.Current().EnableResponseLogs {
			log.Printf("[Messages-Token] CountTokens本地估算: model=%s, input_tokens=%d", model, inputTokens)
		}
	}
}
