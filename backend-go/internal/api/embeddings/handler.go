// Package embeddings 提供 OpenAI Embeddings API 的原样透传代理。
package embeddings

import (
	"bytes"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/api/common"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/streams"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
)

// Handler Embeddings API 代理处理器。
// Embeddings 是独立一等公民：只走 Embeddings 渠道池，请求原样透传到 {baseUrl}/v1/embeddings。
// 不接入内容安全管道（不做敏感数据检测与脱敏），仅负责鉴权、模型映射、调度与故障转移。
func Handler(
	envCfg *config.EnvConfig,
	cfgManager *config.ConfigManager,
	channelScheduler *scheduler.ChannelScheduler,
) gin.HandlerFunc {
	spec := proxycore.ProtocolSpec{
		Kind:    scheduler.ChannelKindEmbeddings,
		LogName: "Embeddings",
		ParseRequest: func(c *proxycore.ProxyContext, body []byte) (string, bool, []string, bool) {
			if len(body) == 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid Embeddings request body"})
				return "", false, nil, false
			}
			var payload map[string]interface{}
			if err := json.Unmarshal(body, &payload); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid Embeddings request body", "detail": err.Error()})
				return "", false, nil, false
			}
			model, _ := payload["model"].(string)
			if strings.TrimSpace(model) == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "model is required"})
				return "", false, nil, false
			}
			return strings.TrimSpace(model), false, extractEmbeddingPrompts(payload["input"]), true
		},
		BuildUpstreamRequest: func(core *proxycore.ProxyContext, up *config.UpstreamConfig, apiKey string, body []byte) (*http.Request, error) {
			return buildUpstreamRequest(core.Request, up, apiKey, body)
		},
		HandleSuccess: func(core *proxycore.ProxyContext, resp *http.Response, up *config.UpstreamConfig, apiKey string, body []byte, startTime time.Time) (*types.Usage, error) {
			c := common.HTTPContext(core)
			return handleSuccess(c, resp, envCfg, startTime, body)
		},
	}
	return func(c *gin.Context) {
		common.RunProxyRequest(c, envCfg, cfgManager, channelScheduler, spec)
	}
}

func buildUpstreamRequest(incoming *http.Request, upstream *config.UpstreamConfig, apiKey string, originalBody []byte) (*http.Request, error) {
	if err := config.ValidateEmbeddingsUpstream(upstream); err != nil {
		return nil, err
	}
	bodyBytes, err := rewriteEmbeddingsPayload(originalBody, upstream)
	if err != nil {
		return nil, err
	}

	url := upstreamreq.BuildUpstreamURL(upstream.GetEffectiveBaseURL(), "/v1", "/embeddings", upstream.UseFullURL)
	req, err := http.NewRequestWithContext(incoming.Context(), http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, &config.ConfigError{Message: fmt.Sprintf("创建 Embeddings 请求失败: %s", err)}
	}

	req.Header = upstreamreq.PrepareUpstreamHeadersFromHeader(incoming.Header, req.URL.Host)
	req.Header.Set("Content-Type", "application/json")
	upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	return req, nil
}

// rewriteEmbeddingsPayload 只改写渠道明确配置的字段：映射模型名；渠道设置了输出维度时覆盖 dimensions。
// 其余字段原样保留。维度为零时不改写 dimensions，由客户端请求决定。
func rewriteEmbeddingsPayload(bodyBytes []byte, upstream *config.UpstreamConfig) ([]byte, error) {
	var payload map[string]interface{}
	decoder := json.NewDecoder(bytes.NewReader(bodyBytes))
	decoder.UseNumber()
	if err := decoder.Decode(&payload); err != nil {
		return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("解析 Embeddings 请求体失败: %w", err)}
	}
	model, ok := payload["model"].(string)
	if !ok || strings.TrimSpace(model) == "" {
		return nil, &proxycore.RequestValidationError{Err: fmt.Errorf("model is required")}
	}
	if mapped := config.ResolveUpstreamModel(model, upstream); strings.TrimSpace(mapped) != "" {
		payload["model"] = mapped
	}
	if upstream.EmbeddingsDimensions > 0 {
		payload["dimensions"] = upstream.EmbeddingsDimensions
	}
	// 兼容旧版快捷测试：会话标识只供网关观测，严格的向量接口不接受这些字段。
	if metadata, ok := payload["metadata"].(map[string]interface{}); ok {
		if purpose, _ := metadata["purpose"].(string); strings.EqualFold(strings.TrimSpace(purpose), "quick_test") {
			for _, field := range []string{"user_id", "session_id", "thread_id"} {
				delete(metadata, field)
			}
		}
	}
	upstreamreq.StripRoutingMetadata(payload)
	bodyBytes, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return nil, &proxycore.RequestValidationError{Err: err}
	}
	return bodyBytes, nil
}

func extractEmbeddingPrompts(input interface{}) []string {
	switch typed := input.(type) {
	case string:
		return proxycore.NormalizePromptTexts(typed)
	case []interface{}:
		prompts := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				prompts = append(prompts, proxycore.NormalizePromptTexts(text)...)
			}
		}
		return prompts
	default:
		return nil
	}
}

func handleSuccess(c *gin.Context, resp *http.Response, envCfg *config.EnvConfig, startTime time.Time, originalBody []byte) (*types.Usage, error) {
	return streams.ForwardJSONWithUsage(c, resp, envCfg, startTime, originalBody, "Embeddings")
}
