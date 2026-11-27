// Package gemini 提供 Gemini API 的处理器
package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/prompt/cacheinject"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/converters/togemini"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// Handler Gemini API 代理处理器
// 支持多渠道调度：当配置多个渠道时自动启用
// Handler Gemini API 代理处理器。
// 使用通用 RunProxyRequest 骨架，通过 ProtocolSpec 注入协议特有逻辑。
func Handler(
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	channelScheduler *scheduler.ChannelScheduler,
	contentSafetyPipelines ...*pipeline.Pipeline,
) gin.HandlerFunc {
	contentSafetyPipeline := pipeline.ResolveContentSafetyPipeline(cfgManager, contentSafetyPipelines...)
	spec := proxycore.ProtocolSpec{
		Kind:         scheduler.ChannelKindGemini,
		LogName:      "Gemini",
		HookPipeline: contentSafetyPipeline,
		ParseRequest: func(c *gin.Context, body []byte) (string, bool, []string, bool) {
			model, action := parseModelAction(c.Param("modelAction"))
			if model == "" {
				writeGeminiError(c, 400, "Model name is required in URL path", "INVALID_ARGUMENT")
				return "", false, nil, false
			}
			// 只代理对话方法。历史实现在这里丢弃 action 并无条件改写为 generateContent，
			// 导致 :embedContent / :predictLongRunning 等请求被当成对话请求发往上游，
			// 上游按对话语义解析后返回难以追溯的错误。未支持的方法必须显式拒绝。
			switch action {
			case actionGenerateContent, actionStreamGenerateContent:
			case "":
				writeGeminiError(c, 400, "Model action is required in URL path, expected /v1beta/models/{model}:{action}", "INVALID_ARGUMENT")
				return "", false, nil, false
			default:
				writeGeminiError(c, 400, fmt.Sprintf("Gemini method \":%s\" is not supported by this proxy; supported: :%s, :%s, :%s",
					action, actionGenerateContent, actionStreamGenerateContent, actionCountTokens), "INVALID_ARGUMENT")
				return "", false, nil, false
			}
			var geminiReq types.GeminiRequest
			if len(body) > 0 {
				if err := json.Unmarshal(body, &geminiReq); err != nil {
					writeGeminiError(c, 400, fmt.Sprintf("Invalid request body: %v", err), "INVALID_ARGUMENT")
					return "", false, nil, false
				}
			}
			c.Set("__gemini_req", &geminiReq)
			isStream := action == actionStreamGenerateContent
			prompts := proxycore.ExtractPromptsFromGemini(geminiReq.Contents)
			return model, isStream, prompts, true
		},
		PreRoute:             nil,
		BuildUpstreamRequest: buildPreparedProviderRequest,
		HandleSuccess: func(c *gin.Context, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error) {
			geminiReq := c.MustGet("__gemini_req").(*types.GeminiRequest)
			model, action := parseModelAction(c.Param("modelAction"))
			return handleSuccess(c, resp, up.ServiceType, envCfg, startTime, geminiReq, model, action == actionStreamGenerateContent)
		},
		HandleAllFailed: func(c *gin.Context, failoverErr *proxycore.FailoverError, lastError error) {
			if failoverErr != nil {
				body, err := pipeline.RestoreAttachedResponseBody(c, failoverErr.Body)
				if err != nil {
					c.JSON(http.StatusInternalServerError, types.GeminiError{Error: types.GeminiErrorDetail{Code: 500, Message: "Sensitive data restoration failed", Status: "INTERNAL"}})
					return
				}
				c.JSON(failoverErr.Status, types.GeminiError{
					Error: types.GeminiErrorDetail{
						Code:    failoverErr.Status,
						Message: string(body),
						Status:  "UNAVAILABLE",
					},
				})
				return
			}
			c.JSON(503, types.GeminiError{
				Error: types.GeminiErrorDetail{
					Code:    503,
					Message: "All channels failed",
					Status:  "UNAVAILABLE",
				},
			})
		},
		HandleAllKeysFailed: func(c *gin.Context, fuzzyMode bool, failoverErr *proxycore.FailoverError, lastError error) {
			if failoverErr != nil {
				body, err := pipeline.RestoreAttachedResponseBody(c, failoverErr.Body)
				if err != nil {
					c.JSON(http.StatusInternalServerError, types.GeminiError{Error: types.GeminiErrorDetail{Code: 500, Message: "Sensitive data restoration failed", Status: "INTERNAL"}})
					return
				}
				c.JSON(failoverErr.Status, types.GeminiError{
					Error: types.GeminiErrorDetail{
						Code:    failoverErr.Status,
						Message: string(body),
						Status:  "UNAVAILABLE",
					},
				})
				return
			}
			c.JSON(503, types.GeminiError{
				Error: types.GeminiErrorDetail{
					Code:    503,
					Message: "All keys failed",
					Status:  "UNAVAILABLE",
				},
			})
		},
	}
	return func(c *gin.Context) {
		// :countTokens 是纯计量方法，不需要上游渠道；与 Messages 的 count_tokens 一样
		// 在本地估算，避免占用渠道配额、熔断计数和会话观测。
		if _, action := parseModelAction(c.Param("modelAction")); action == actionCountTokens {
			handleCountTokens(c, envCfg)
			return
		}
		proxycore.RunProxyRequest(c, envCfg, cfgManager, channelScheduler, spec)
	}
}

// handleCountTokens 本地处理 :countTokens，返回 Gemini 原生响应体形状 {"totalTokens": N}。
func handleCountTokens(c *gin.Context, envCfg *config.EnvConfig) {
	middleware.ProxyAuthMiddleware(envCfg)(c)
	if c.IsAborted() {
		return
	}

	bodyBytes, err := proxycore.ReadRequestBody(c, envCfg.Current().MaxRequestBodySize)
	if err != nil {
		// ReadRequestBody 已写出错误响应
		return
	}

	if model, _ := parseModelAction(c.Param("modelAction")); model == "" {
		writeGeminiError(c, 400, "Model name is required in URL path", "INVALID_ARGUMENT")
		return
	}
	totalTokens, err := tokenusage.EstimateGeminiRequestTokens(bodyBytes)
	if err != nil {
		writeGeminiError(c, http.StatusBadRequest, fmt.Sprintf("Invalid request body: %v", err), "INVALID_ARGUMENT")
		return
	}
	if envCfg.Current().EnableResponseLogs {
		log.Printf("[Gemini-Token] CountTokens本地估算: %d", totalTokens)
	}
	c.JSON(http.StatusOK, gin.H{"totalTokens": totalTokens})
}

// writeGeminiError 按 Gemini 错误信封格式返回错误，避免各分支重复五段结构。
func writeGeminiError(c *gin.Context, status int, message string, statusText string) {
	c.JSON(status, types.GeminiError{
		Error: types.GeminiErrorDetail{
			Code:    status,
			Message: message,
			Status:  statusText,
		},
	})
}

// Gemini 模型方法名。本项目只代理对话类方法，countTokens 在本地估算。
const (
	actionGenerateContent       = "generateContent"
	actionStreamGenerateContent = "streamGenerateContent"
	actionCountTokens           = "countTokens"
)

// parseModelAction 拆分 URL 参数中的模型名与方法名。
// 输入: "/gemini-2.0-flash:generateContent" → ("gemini-2.0-flash", "generateContent")
// 输入: "/gemini-2.0-flash" → ("gemini-2.0-flash", "")
func parseModelAction(param string) (model string, action string) {
	param = strings.TrimPrefix(param, "/")
	// 免费模型 ID 可能包含 :free，只有末尾冒号后才是 Gemini 操作名。
	if idx := strings.LastIndex(param, ":"); idx > 0 {
		return param[:idx], param[idx+1:]
	}
	return param, ""
}

// handleMultiChannel 处理多渠道 Gemini 请求
func ensureThoughtSignatures(geminiReq *types.GeminiRequest) {
	for i := range geminiReq.Contents {
		for j := range geminiReq.Contents[i].Parts {
			part := &geminiReq.Contents[i].Parts[j]
			if part.FunctionCall != nil && part.FunctionCall.ThoughtSignature == "" {
				if part.ThoughtSignature != "" {
					part.FunctionCall.ThoughtSignature = part.ThoughtSignature
				} else {
					part.FunctionCall.ThoughtSignature = types.DummyThoughtSignature
				}
			}
		}
	}
}

// stripThoughtSignature 移除所有 part 与 functionCall 的思考签名字段。
// 用于兼容旧版 Gemini API（不支持该字段）
func stripThoughtSignature(geminiReq *types.GeminiRequest) {
	for i := range geminiReq.Contents {
		for j := range geminiReq.Contents[i].Parts {
			part := &geminiReq.Contents[i].Parts[j]
			part.ThoughtSignature = ""
			if part.FunctionCall != nil {
				// 使用特殊标记表示需要完全移除字段
				part.FunctionCall.ThoughtSignature = types.StripThoughtSignatureMarker
			}
		}
	}
}

// cloneGeminiRequest 深拷贝 GeminiRequest（通过 JSON 序列化/反序列化）
func cloneGeminiRequest(req *types.GeminiRequest) *types.GeminiRequest {
	clone := &types.GeminiRequest{}
	data, _ := json.Marshal(req)
	json.Unmarshal(data, clone)
	return clone
}

// buildProviderRequest 构建上游请求。
// action 必须是 ParseRequest 已放行的对话方法（generateContent / streamGenerateContent），
// 直接用于上游 URL，不再由流式标记反推，避免再次出现「静默改写方法」的问题。
func buildPreparedProviderRequest(c *gin.Context, upstream *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
	// 编排与安全管线可能更新正文，原生 RawJSON 和跨协议 DTO 必须来自同一份最终输入。
	var request types.GeminiRequest
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, fmt.Errorf("解析待转发 Gemini 请求失败: %w", err)
	}
	model, action := parseModelAction(c.Param("modelAction"))
	return buildProviderRequest(c, upstream, upstream.GetEffectiveBaseURL(), apiKey, &request, model, action)
}

func buildProviderRequest(
	c *gin.Context,
	upstream *config.UpstreamConfig,
	baseURL string,
	apiKey string,
	geminiReq *types.GeminiRequest,
	model string,
	action string,
) (*http.Request, error) {
	if geminiReq.CachedContent != "" && upstream.ServiceType != "gemini" && upstream.ServiceType != "" {
		return nil, &types.UnsupportedProtocolError{Err: fmt.Errorf("Gemini cachedContent 引用不能转换到 %s；请提供完整上下文或选择 Gemini 上游", upstream.ServiceType)}
	}
	// 应用模型映射
	mappedModel := config.ResolveUpstreamModel(model, upstream)
	if converters.HasChannelReasoningOverride(upstream) {
		// 每次候选使用独立配置，不污染后续渠道或原请求的思考设置。
		requestCopy := *geminiReq
		if geminiReq.GenerationConfig != nil {
			generationCopy := *geminiReq.GenerationConfig
			generationCopy.ThinkingConfig = nil
			requestCopy.GenerationConfig = &generationCopy
		}
		geminiReq = &requestCopy
	}

	var requestBody []byte
	var url string
	var err error

	isStream := action == actionStreamGenerateContent

	switch upstream.ServiceType {
	case "claude":
		// Claude 上游：需要转换
		claudeReq, err := converters.GeminiToClaudeRequest(geminiReq, mappedModel)
		if err != nil {
			return nil, err
		}
		claudeReq["stream"] = isStream
		requestBody, err = json.Marshal(claudeReq)
		if err != nil {
			return nil, err
		}
		url = upstreamreq.BuildUpstreamURL(baseURL, "/v1", "/messages", upstream.UseFullURL)

	case "openai":
		// OpenAI 上游：需要转换
		openaiReq, err := converters.GeminiToOpenAIRequest(geminiReq, mappedModel)
		if err != nil {
			return nil, err
		}
		openaiReq["stream"] = isStream
		requestBody, err = json.Marshal(openaiReq)
		if err != nil {
			return nil, err
		}
		url = upstreamreq.BuildUpstreamURL(baseURL, "/v1", "/chat/completions", upstream.UseFullURL)

	case "responses":
		// OpenAI Responses 上游：需要转换
		responsesReq, err := converters.GeminiToResponsesRequest(geminiReq, mappedModel)
		if err != nil {
			return nil, err
		}
		responsesReq["stream"] = isStream
		requestBody, err = json.Marshal(responsesReq)
		if err != nil {
			return nil, err
		}
		url = upstreamreq.BuildUpstreamURL(baseURL, "/v1", "/responses", upstream.UseFullURL)

	default:
		requestBody, err = togemini.NativeRequest(geminiReq, upstream.StripThoughtSignature, upstream.InjectDummyThoughtSignature)
		if err != nil {
			return nil, err
		}
		url = upstreamreq.BuildUpstreamURL(baseURL, "/v1beta", fmt.Sprintf("/models/%s:%s", mappedModel, action), upstream.UseFullURL)
		if isStream && !upstream.UseFullURL {
			url += "?alt=sse"
		}
	}

	requestBody, err = converters.ApplyChannelReasoningOverride(requestBody, upstream, mappedModel)
	if err != nil {
		return nil, err
	}
	if upstream.ServiceType == "claude" && !upstream.DisablePromptCacheInjection {
		requestBody, _, _ = cacheinject.InjectPromptCacheBreakpoints(requestBody)
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), "POST", url, bytes.NewReader(requestBody))
	if err != nil {
		return nil, err
	}

	// 使用统一的头部处理逻辑（透明代理）
	// 保留客户端的大部分 headers，只移除/替换必要的认证和代理相关 headers
	req.Header = upstreamreq.PrepareUpstreamHeaders(c, req.URL.Host)

	// 设置 Content-Type（覆盖可能来自客户端的值）
	req.Header.Set("Content-Type", "application/json")

	// 设置认证头
	switch upstream.ServiceType {
	case "gemini":
		upstreamreq.SetGeminiAuthenticationHeader(req.Header, apiKey)
	case "claude":
		upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "openai", "responses":
		upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	default:
		upstreamreq.SetGeminiAuthenticationHeader(req.Header, apiKey)
	}

	return req, nil
}

// handleSuccess 处理成功的响应
func handleSuccess(
	c *gin.Context,
	resp *http.Response,
	upstreamType string,
	envCfg *config.EnvConfig,
	startTime time.Time,
	geminiReq *types.GeminiRequest,
	model string,
	isStream bool,
) (*types.Usage, error) {
	envCfg = proxycore.RequestLogEnv(c, envCfg)
	defer resp.Body.Close()

	if isStream {
		return handleStreamSuccess(c, resp, upstreamType, envCfg, startTime, model)
	}

	// 非流式响应处理
	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		c.JSON(500, types.GeminiError{
			Error: types.GeminiErrorDetail{
				Code:    500,
				Message: "Failed to read response",
				Status:  "INTERNAL",
			},
		})
		return nil, err
	}

	decompressedBytes, wasDecoded, decompressErr := codec.DecompressResponseBodyIfNeeded(resp, bodyBytes, envCfg.Current().MaxRequestBodySize)
	if decompressErr != nil {
		log.Printf("[Gemini-Response] 错误: 解码上游响应体失败: %v", decompressErr)
		c.JSON(http.StatusBadGateway, types.GeminiError{
			Error: types.GeminiErrorDetail{
				Code:    502,
				Message: "Failed to decode upstream response",
				Status:  "UNAVAILABLE",
			},
		})
		return nil, decompressErr
	}
	if wasDecoded {
		bodyBytes = decompressedBytes
		upstreamreq.StripEntityHeadersForRebuiltBody(resp.Header)
		resp.Header.Del("Content-Encoding")
	}

	if envCfg.Current().EnableResponseLogs {
		responseTime := time.Since(startTime).Milliseconds()
		log.Printf("[Gemini-Timing] 响应完成: %dms, 状态: %d", responseTime, resp.StatusCode)
	}
	writeResponse := func(body []byte) error {
		checkedBody, err := pipeline.RunAttachedPostResponseHooks(c.Request.Context(), c, body, resp)
		if err != nil {
			return err
		}
		proxycore.MarkRequestLogFirstToken(c)
		return common.WriteJSONResponse(c, resp.StatusCode, checkedBody)
	}

	// 根据上游类型转换响应
	var geminiResp *types.GeminiResponse

	if upstreamType != "gemini" {
		if err := contract.ValidateResponse(upstreamType, bodyBytes); err != nil {
			return nil, err
		}
	}
	switch upstreamType {
	case "gemini":
		root := gjson.ParseBytes(bodyBytes)
		if !gjson.ValidBytes(bodyBytes) || !root.IsObject() || root.Get("error").Exists() {
			return nil, fmt.Errorf("上游 Gemini 响应必须为成功 JSON 对象")
		}
		if !root.Get("candidates").IsArray() && !root.Get("promptFeedback").IsObject() {
			return nil, fmt.Errorf("上游 Gemini 响应缺少 candidates 或 promptFeedback")
		}
		// 直接解析 Gemini 响应
		if err := json.Unmarshal(bodyBytes, &geminiResp); err != nil {
			return nil, fmt.Errorf("转换 %s 响应失败: %w", upstreamType, err)
		}

	case "claude":
		// 转换 Claude 响应为 Gemini 格式
		var claudeResp map[string]interface{}
		decoder := json.NewDecoder(bytes.NewReader(bodyBytes))
		decoder.UseNumber()
		if err := decoder.Decode(&claudeResp); err != nil {
			return nil, fmt.Errorf("转换 %s 响应失败: %w", upstreamType, err)
		}
		geminiResp, err = togemini.ClaudeResponse(claudeResp)
		if err != nil {
			return nil, fmt.Errorf("转换 %s 响应失败: %w", upstreamType, err)
		}

	case "openai":
		// 转换 OpenAI 响应为 Gemini 格式
		var openaiResp map[string]interface{}
		if err := json.Unmarshal(bodyBytes, &openaiResp); err != nil {
			return nil, fmt.Errorf("转换 %s 响应失败: %w", upstreamType, err)
		}
		geminiResp, err = togemini.ChatResponse(openaiResp)
		if err != nil {
			return nil, fmt.Errorf("转换 %s 响应失败: %w", upstreamType, err)
		}

	case "responses":
		// 转换 OpenAI Responses 响应为 Gemini 格式
		geminiResp, err = togemini.ResponsesResponse(bodyBytes)
		if err != nil {
			return nil, fmt.Errorf("转换 %s 响应失败: %w", upstreamType, err)
		}

	default:
		return nil, fmt.Errorf("不支持的 Gemini 上游协议: %q", upstreamType)
	}

	if geminiResp == nil {
		return nil, fmt.Errorf("上游 Gemini 响应不能为 null")
	}
	respBytes := bodyBytes
	if upstreamType != "gemini" {
		respBytes, err = json.Marshal(geminiResp)
		if err != nil {
			return nil, fmt.Errorf("编码 Gemini 响应失败: %w", err)
		}
	}

	if err := writeResponse(respBytes); err != nil {
		return nil, err
	}
	if upstreamType == "claude" || upstreamType == "openai" || upstreamType == "responses" {
		// Gemini 响应格式没有缓存写入字段；内部记账和保活基线必须使用实际上游用量。
		return tokenusage.ExtractJSONUsage(bodyBytes), nil
	}

	// 提取 usage 统计
	var usage *types.Usage
	if geminiResp.UsageMetadata != nil {
		// promptTokenCount 含 cachedContentTokenCount，无条件扣除。
		// 两种来源都成立，不需要分支：
		//   原生 Gemini 上游：promptTokenCount 本就含缓存，扣掉即得新增输入；
		//   协议转换（如 claude 上游经 ClaudeResponseToGemini）：转换器先把 cacheRead
		//   加回 PromptTokenCount 并填 CachedContentTokenCount，这里再减回来，净结果一致。
		// 扣减口径收敛在 tokenusage.UncachedInputTokens。
		actualInputTokens := tokenusage.UncachedInputTokens(geminiResp.UsageMetadata.PromptTokenCount, geminiResp.UsageMetadata.CachedContentTokenCount)
		// candidatesTokenCount 不含 thoughtsTokenCount，两者相加才是完整输出。指标必须按
		// 完整输出记，否则 Gemini 渠道的用量统计比其它渠道系统性偏低、跨渠道不可比
		// （合并口径收敛在 tokenusage.GeminiOutputTokens，官方证据见 types.ClaudeOutputTokensDetails）。
		// 注意这里只改指标口径：透传给客户端的 Gemini 原生响应体保持原生语义不动，
		// 原生客户端按 candidatesTokenCount + thoughtsTokenCount 自行求和。
		thoughtsTokens := geminiResp.UsageMetadata.ThoughtsTokenCount
		usage = &types.Usage{
			UnattributedCacheInput: tokenusage.UnattributedCacheInput(geminiResp.UsageMetadata.PromptTokenCount, geminiResp.UsageMetadata.CachedContentTokenCount),
			InputTokens:            actualInputTokens,
			OutputTokens:           tokenusage.GeminiOutputTokens(geminiResp.UsageMetadata.CandidatesTokenCount, thoughtsTokens),
			CacheReadInputTokens:   geminiResp.UsageMetadata.CachedContentTokenCount,
		}
		if thoughtsTokens > 0 {
			usage.OutputTokensDetails = &types.ClaudeOutputTokensDetails{ThinkingTokens: thoughtsTokens}
		}
	}

	return usage, nil
}
