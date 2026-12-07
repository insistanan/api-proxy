package main

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/chat"
	"insistanan/api-proxy/internal/api/decisions"
	"insistanan/api-proxy/internal/api/embeddings"
	"insistanan/api-proxy/internal/api/gemini"
	"insistanan/api-proxy/internal/api/images"
	"insistanan/api-proxy/internal/api/messages"
	"insistanan/api-proxy/internal/api/modelapi"
	"insistanan/api-proxy/internal/api/responses"
	"insistanan/api-proxy/internal/protocol/tokenusage"
)

// setupProxyEndpoints 注册各协议代理端点。
func (a *app) setupProxyEndpoints(r *gin.Engine) {
	// 仅代理端点注入用量采集，管理操作不会形成用量记录。
	proxy := r.Group("")
	if a.usageLedger != nil {
		proxy.Use(func(c *gin.Context) {
			if a.usageLedger.Enabled() {
				c.Request = c.Request.WithContext(tokenusage.WithRecorder(c.Request.Context(), a.usageLedger.Record))
			}
			c.Next()
		})
	}
	// 代理端点 - Messages API
	proxy.POST("/v1/messages", messages.Handler(a.envCfg, a.cfgManager, a.channelScheduler, a.contentSafetyPipeline))
	r.POST("/v1/messages/count_tokens", messages.CountTokensHandler(a.envCfg, a.cfgManager, a.channelScheduler))

	// 模型目录只读取本地分组配置，按入口协议筛选并输出客户端所需格式。
	modelapi.RegisterRoutes(r, a.envCfg, a.cfgManager)

	// 代理端点 - Responses API
	proxy.POST("/v1/responses", responses.Handler(a.envCfg, a.cfgManager, a.sessionManager, a.channelScheduler, a.contentSafetyPipeline))
	proxy.POST("/v1/responses/compact", responses.CompactHandler(a.envCfg, a.cfgManager, a.sessionManager, a.channelScheduler, a.contentSafetyPipeline))

	// 代理端点 - Chat Completions API (OpenAI-compatible 原生协议)
	proxy.POST("/v1/chat/completions", chat.Handler(a.envCfg, a.cfgManager, a.channelScheduler, a.contentSafetyPipeline))
	// 代理端点 - Images API (OpenAI-compatible 独立协议)
	proxy.POST("/v1/images/generations", images.Handler(a.envCfg, a.cfgManager, a.channelScheduler, "/images/generations", a.contentSafetyPipeline))
	proxy.POST("/v1/images/edits", images.Handler(a.envCfg, a.cfgManager, a.channelScheduler, "/images/edits", a.contentSafetyPipeline))
	proxy.POST("/v1/images/variations", images.Handler(a.envCfg, a.cfgManager, a.channelScheduler, "/images/variations", a.contentSafetyPipeline))

	// 代理端点 - Embeddings API (OpenAI-compatible 独立协议)
	proxy.POST("/v1/embeddings", embeddings.Handler(a.envCfg, a.cfgManager, a.channelScheduler))
	// 代理端点 - Decisions API (独立协议)
	proxy.POST("/v1/decisions", decisions.Handler(a.envCfg, a.cfgManager, a.channelScheduler))

	// 代理端点 - Gemini API (原生协议)
	// 使用通配符捕获 model:action 格式，如 gemini-pro:generateContent
	// 路径格式：/v1beta/models/{model}:generateContent (Gemini 原生格式)
	proxy.POST("/v1beta/models/*modelAction", gemini.Handler(a.envCfg, a.cfgManager, a.channelScheduler, a.contentSafetyPipeline))
}
