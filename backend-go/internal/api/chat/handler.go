// Package chat 提供 OpenAI Chat Completions API 的代理处理器。
package chat

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// Handler 只走 Chat 渠道池，不做跨协议转换。
func Handler(
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	channelScheduler *scheduler.ChannelScheduler,
	contentSafetyPipelines ...*pipeline.Pipeline,
) http.HandlerFunc {
	spec := proxycore.ProtocolSpec{
		Kind:                 scheduler.ChannelKindChat,
		LogName:              "Chat",
		HookPipeline:         pipeline.ResolveContentSafetyPipeline(cfgManager, contentSafetyPipelines...),
		ParseRequest:         parseChatRequest,
		BuildUpstreamRequest: buildChatUpstreamRequest,
		HandleSuccess: func(core *proxycore.ProxyContext, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error) {
			return handleSuccess(common.HTTPContext(core), resp, envCfg, startTime, core.State.Stream, body)
		},
	}
	return common.Handle(func(c *common.Context) {
		common.RunProxyRequest(c, envCfg, cfgManager, channelScheduler, spec)
	})
}

func parseChatRequest(c *proxycore.ProxyContext, body []byte) (string, bool, []string, bool) {
	if len(body) == 0 {
		c.WriteError(http.StatusBadRequest, "INVALID_REQUEST_BODY", "Chat Completions 请求体不能为空")
		return "", false, nil, false
	}
	request, err := converters.DecodeChatRequest(body)
	if err != nil {
		c.WriteError(http.StatusBadRequest, "INVALID_REQUEST_BODY", fmt.Sprintf("Chat Completions 请求体无效: %v", err))
		return "", false, nil, false
	}
	model := request.Model
	if strings.TrimSpace(model) == "" {
		c.WriteError(http.StatusBadRequest, "MODEL_REQUIRED", "model 不能为空")
		return "", false, nil, false
	}
	if modelcatalog.IsRetiredChatAlias(model) {
		c.WriteError(http.StatusBadRequest, "RETIRED_MODEL_ALIAS", "旧 Chat 渠道别名已停用，请从 /v1/models 选择分组模型，或使用渠道配置的模型名")
		return "", false, nil, false
	}
	c.State.ParsedBodyMap, c.State.ParsedBodyBytes = request.Payload, body
	return model, request.Stream, proxycore.ExtractPromptsFromOpenAI(request.Messages), true
}

func buildChatUpstreamRequest(c *proxycore.ProxyContext, upstream *config.UpstreamConfig, apiKey string, _ []byte) (*http.Request, error) {
	// 同候选图片降级等兼容重试只替换当前请求体，不改写调度器持有的初始正文。
	body, err := upstreamreq.ReadBufferedBody(c.Request)
	if err != nil {
		return nil, err
	}
	bodyBytes, err := prepareChatUpstreamBody(&c.State, body, upstream)
	if err != nil {
		return nil, err
	}
	url := upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", "/chat/completions", upstream.UseFullURL)
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("创建 Chat 请求失败: %w", err)
	}
	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(c.Request.Header, req.URL.Host)
	if enabled, identity := upstream.ResolveClientIdentity(); enabled && identity == upstreamreq.IdentityKindAntigravity {
		bodyBytes, err = upstreamreq.ApplyDisguisedIdentity(req, bodyBytes, identity, upstreamreq.BodyFormatChat, c.State.Stream)
		if err != nil {
			return nil, err
		}
	}
	upstreamreq.SetReplayableBody(req, bodyBytes)
	upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	return req, nil
}

func prepareChatUpstreamBody(state *proxycore.RequestState, body []byte, upstream *config.UpstreamConfig) ([]byte, error) {
	if !proxycore.SameBodySlice(state.ParsedBodyBytes, body) || state.ParsedBodyMap == nil {
		// 安全管线改写后不能使用入口原文，也不把任何候选的改写结果写回缓存。
		payload, err := converters.DecodeChatPayload(body)
		if err != nil {
			return nil, fmt.Errorf("解析 Chat 请求体失败: %w", err)
		}
		state.ParsedBodyMap, state.ParsedBodyBytes = payload, body
	}
	payload := maps.Clone(state.ParsedBodyMap)
	model, _ := payload["model"].(string)
	if strings.TrimSpace(model) == "" {
		return nil, fmt.Errorf("model is required")
	}
	if mapped := config.ResolveUpstreamModel(model, upstream); strings.TrimSpace(mapped) != "" {
		model = mapped
		payload["model"] = model
	}
	if converters.HasChannelReasoningOverride(upstream) {
		converters.RemovePayloadReasoningParameters(payload)
	}
	if err := converters.NormalizeChatReasoningEffort(payload); err != nil {
		return nil, err
	}
	if err := converters.SanitizeOpenAIChatPayload(payload); err != nil {
		if types.IsUnsupportedProtocol(err) {
			return nil, err
		}
		return nil, &types.InvalidRequestError{Err: err}
	}
	if upstream != nil && upstream.DisablePromptCacheKey {
		delete(payload, "prompt_cache_key")
		delete(payload, "prompt_cache_retention")
	}
	prepareChatForwardingFields(payload)
	encoded, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return nil, err
	}
	return converters.ApplyChannelRequestOverrides(encoded, upstream, model)
}

func prepareChatForwardingFields(payload map[string]any) {
	if metadata, ok := payload["metadata"].(map[string]any); ok {
		// 原生 Chat 也省略客户端显式传入的空 metadata。
		if len(metadata) == 0 {
			delete(payload, "metadata")
		} else {
			payload["metadata"] = maps.Clone(metadata)
			upstreamreq.StripRoutingMetadata(payload)
		}
	}
	if payload["stream"] != true {
		return
	}
	options, _ := payload["stream_options"].(map[string]any)
	if _, exists := options["include_usage"]; exists {
		return
	}
	if options == nil {
		options = make(map[string]any)
	} else {
		options = maps.Clone(options)
	}
	options["include_usage"] = true
	payload["stream_options"] = options
}

func handleSuccess(c *common.Context, resp *http.Response, envCfg *config.EnvConfig, startTime time.Time, isStream bool, originalBody []byte) (*types.Usage, error) {
	envCfg = common.RequestLogEnv(c, envCfg)
	if isStream {
		return handleStreamSuccess(c, resp, envCfg, startTime)
	}

	bodyBytes, err := common.ReadProxyJSON(c, resp, envCfg, startTime, scheduler.ChannelKindChat, "Chat")
	if err != nil {
		return nil, err
	}

	usage := extractChatUsage(bodyBytes)
	if usage != nil && usage.InputTokens == 0 && usage.PromptTokens > 0 {
		usage.InputTokens = usage.PromptTokens
	}
	if usage != nil && usage.OutputTokens == 0 && usage.CompletionTokens > 0 {
		usage.OutputTokens = usage.CompletionTokens
	}
	if usage == nil {
		usage = &types.Usage{InputTokens: tokenusage.EstimateTokens(string(originalBody)), Estimated: true}
	}
	bodyBytes, err = pipeline.RunAttachedPostResponseHooks(c.Request.Context(), common.ProxyContext(c), bodyBytes)
	if err != nil {
		return nil, err
	}
	return usage, common.WriteUpstreamJSON(c, resp, resp.StatusCode, bodyBytes)
}
