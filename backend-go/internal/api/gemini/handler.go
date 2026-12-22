// Package gemini 提供 Gemini API 的处理器
package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/converters/togemini"
	"insistanan/api-proxy/internal/protocol/prompt"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// Handler 通过公共调度器处理 Gemini 请求，countTokens 在本地执行。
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
		ParseRequest: func(core *proxycore.ProxyContext, body []byte) (string, bool, []string, bool) {
			c := common.HTTPContext(core)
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
			common.RequestState(c).GeminiRequest = &geminiReq
			isStream := action == actionStreamGenerateContent
			prompts := proxycore.ExtractPromptsFromGemini(geminiReq.Contents)
			return model, isStream, prompts, true
		},
		PreRoute: nil,
		BuildUpstreamRequest: func(core *proxycore.ProxyContext, up *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
			return buildPreparedProviderRequest(common.HTTPContext(core), up, apiKey, body)
		},
		HandleSuccess: func(core *proxycore.ProxyContext, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error) {
			c := common.HTTPContext(core)
			_, action := parseModelAction(c.Param("modelAction"))
			return handleSuccess(c, resp, up.ServiceType, envCfg, startTime, action == actionStreamGenerateContent)
		},
		HandleAllFailed: func(core *proxycore.ProxyContext, failure *proxycore.FailoverError, _ error) {
			c := common.HTTPContext(core)
			writeGeminiFailoverError(c, failure, "All channels failed", cfgManager.GetFuzzyModeEnabledForProtocol(string(scheduler.ChannelKindGemini)))
		},
		HandleAllKeysFailed: func(core *proxycore.ProxyContext, fuzzy bool, failure *proxycore.FailoverError, _ error) {
			c := common.HTTPContext(core)
			writeGeminiFailoverError(c, failure, "All keys failed", fuzzy)
		},
	}
	return func(c *gin.Context) {
		// :countTokens 是纯计量方法，不需要上游渠道；与 Messages 的 count_tokens 一样
		// 在本地估算，避免占用渠道配额、熔断计数和会话观测。
		if _, action := parseModelAction(c.Param("modelAction")); action == actionCountTokens {
			handleCountTokens(c, envCfg)
			return
		}
		common.RunProxyRequest(c, envCfg, cfgManager, channelScheduler, spec)
	}
}

// handleCountTokens 本地处理 :countTokens，返回 Gemini 原生响应体形状 {"totalTokens": N}。
func handleCountTokens(c *gin.Context, envCfg *config.EnvConfig) {
	middleware.ProxyAuthMiddleware(envCfg)(c)
	if c.IsAborted() {
		return
	}

	bodyBytes, err := common.ReadRequestBody(c, envCfg.Current().MaxRequestBodySize)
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

func writeGeminiFailoverError(c *gin.Context, failure *proxycore.FailoverError, fallback string, fuzzy bool) {
	if failure == nil {
		writeGeminiError(c, http.StatusServiceUnavailable, fallback, "UNAVAILABLE")
		return
	}
	message, status := "Upstream rate limit reached", "UNAVAILABLE"
	if failure.Status != http.StatusTooManyRequests || !fuzzy {
		body, err := pipeline.RestoreAttachedResponseBody(common.ProxyContext(c), failure.Body)
		if err != nil {
			writeGeminiError(c, http.StatusInternalServerError, "Sensitive data restoration failed", "INTERNAL")
			return
		}
		message = string(body)
	}
	if failure.Status == http.StatusTooManyRequests {
		status = "RESOURCE_EXHAUSTED"
		c.Header("Retry-After", failure.RetryAfter())
	}
	writeGeminiError(c, failure.Status, message, status)
}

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

// buildPreparedProviderRequest 解析终态正文并构建上游请求。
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

var convertedEndpoints = map[string]string{"claude": "/messages", "openai": "/chat/completions", "responses": "/responses"}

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

	format := upstreamreq.BodyFormatGemini
	if endpoint := convertedEndpoints[upstream.ServiceType]; endpoint != "" {
		format = upstreamreq.BodyFormatForServiceType(upstream.ServiceType)
		payload, err := converters.ConvertGeminiRequestToUpstream(geminiReq, mappedModel, upstream.ServiceType, upstream)
		if err != nil {
			return nil, err
		}
		payload["stream"] = isStream
		requestBody, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		url = upstreamreq.BuildUpstreamURL(baseURL, "/v1", endpoint, upstream.UseFullURL)
	} else {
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
		requestBody, _, _ = prompt.InjectPromptCacheBreakpoints(requestBody)
	}
	requestBody, err = converters.ApplyChannelExtraParams(requestBody, upstream)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), "POST", url, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(c.Request.Header, req.URL.Host)
	if enabled, identity := upstream.ResolveClientIdentity(); enabled && identity == upstreamreq.IdentityKindAntigravity {
		requestBody, err = upstreamreq.ApplyDisguisedIdentity(req, requestBody, identity, format, isStream)
		if err != nil {
			return nil, err
		}
	}
	upstreamreq.SetReplayableBody(req, requestBody)

	// 设置 Content-Type（覆盖可能来自客户端的值）
	req.Header.Set("Content-Type", "application/json")

	// 设置认证头
	switch upstream.ServiceType {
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
	isStream bool,
) (*types.Usage, error) {
	envCfg = common.RequestLogEnv(c, envCfg)
	defer resp.Body.Close()

	if isStream {
		return handleStreamSuccess(c, resp, upstreamType, envCfg, startTime)
	}

	// 非流式响应处理
	bodyBytes, err := common.ReadProxyJSON(c, resp, envCfg, startTime, "Gemini")
	if err != nil {
		return nil, err
	}

	writeResponse := func(body []byte) error {
		checkedBody, err := pipeline.RunAttachedPostResponseHooks(c.Request.Context(), common.ProxyContext(c), body)
		if err != nil {
			return err
		}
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
			return nil, fmt.Errorf("%w：上游 Gemini 响应必须为成功 JSON 对象", codec.ErrInvalidResponse)
		}
		if !root.Get("candidates").IsArray() && !root.Get("promptFeedback").IsObject() {
			return nil, fmt.Errorf("%w：上游 Gemini 响应缺少 candidates 或 promptFeedback", codec.ErrInvalidResponse)
		}
		// 直接解析 Gemini 响应
		if err := json.Unmarshal(bodyBytes, &geminiResp); err != nil {
			return nil, fmt.Errorf("%w (%s): %w", codec.ErrResponseConversion, upstreamType, err)
		}

	case "claude", "openai":
		var payload map[string]interface{}
		decoder := json.NewDecoder(bytes.NewReader(bodyBytes))
		if upstreamType == "claude" {
			decoder.UseNumber()
		}
		if err := decoder.Decode(&payload); err != nil {
			return nil, fmt.Errorf("%w (%s): %w", codec.ErrResponseConversion, upstreamType, err)
		}
		if upstreamType == "claude" {
			geminiResp, err = togemini.ClaudeResponse(payload)
		} else {
			geminiResp, err = togemini.ChatResponse(payload)
		}

	case "responses":
		geminiResp, err = togemini.ResponsesResponse(bodyBytes)

	default:
		return nil, fmt.Errorf("不支持的 Gemini 上游协议: %q", upstreamType)
	}
	if err != nil {
		return nil, fmt.Errorf("%w (%s): %w", codec.ErrResponseConversion, upstreamType, err)
	}

	if geminiResp == nil {
		return nil, fmt.Errorf("%w：上游 Gemini 响应不能为 null", codec.ErrInvalidResponse)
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

	return tokenusage.GeminiUsageFromMetadata(geminiResp.UsageMetadata), nil
}
