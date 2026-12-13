// Package embeddings 提供 OpenAI Embeddings API 的原样透传代理。
package embeddings

import (
	"context"
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/streams"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/proxycore"
	"time"
)

var nativeJSON = streams.NativeJSONSpec{
	Kind:             scheduler.ChannelKindEmbeddings,
	LogName:          "Embeddings",
	Path:             "/embeddings",
	ValidateUpstream: config.ValidateEmbeddingsUpstream,

	ExtractPrompts: func(payload map[string]any) []string {
		return extractEmbeddingPrompts(payload["input"])
	},
	EditPayload: func(payload map[string]any, upstream *config.UpstreamConfig) {
		if upstream.EmbeddingsDimensions > 0 {
			payload["dimensions"] = upstream.EmbeddingsDimensions
		}
	},
}

type Local func(context.Context, string, []string, bool) ([][]float32, int, error)

func WithLocal(env *config.EnvConfig, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler, embed Local) gin.HandlerFunc {
	spec := nativeJSON
	spec.PreRoute = func(c *proxycore.ProxyContext, body []byte, model, _ string, _ time.Time) bool {
		return serveLocal(c, body, model, embed)
	}
	return spec.Handler(env, cfg, sch)
}

// Handler Embeddings API 代理处理器。
// Embeddings 是独立一等公民：只走 Embeddings 渠道池，请求原样透传到 {baseUrl}/v1/embeddings。
// 不接入内容安全管道（不做敏感数据检测与脱敏），仅负责鉴权、模型映射、调度与故障转移。
func Handler(env *config.EnvConfig, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler) gin.HandlerFunc {
	return nativeJSON.Handler(env, cfg, sch)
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
