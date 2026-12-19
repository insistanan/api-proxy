package main

import (
	"strings"

	"github.com/gin-gonic/gin"

	adminagentflow "insistanan/api-proxy/internal/api/admin/agentflow"
	"insistanan/api-proxy/internal/api/chat"
	apiclients "insistanan/api-proxy/internal/api/clients"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/api/decisions"
	"insistanan/api-proxy/internal/api/embeddings"
	"insistanan/api-proxy/internal/api/gemini"
	"insistanan/api-proxy/internal/api/images"
	"insistanan/api-proxy/internal/api/messages"
	"insistanan/api-proxy/internal/api/modelapi"
	"insistanan/api-proxy/internal/api/responses"
	"insistanan/api-proxy/internal/api/search"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/proxycore"
)

// setupProxyEndpoints 注册各协议代理端点。
func (a *app) setupProxyEndpoints(r *gin.Engine) {
	modelapi.RegisterRoutes(r, a.envCfg, a.cfgManager)
	apiclients.RegisterBuiltinProxyConfig(r, a.envCfg, a.cfgManager)
	adminagentflow.RegisterProxy(r, a.envCfg, a.agentFlowStore)
	r.POST("/v1/messages/count_tokens", messages.CountTokensHandler(a.envCfg, a.cfgManager, a.channelScheduler))
	a.registerProxyHandlers(r.Group(""))

	// 浏览器调用先验证登录密码，再由服务端注入代理凭据；外部代理入口只接受 API 密钥。
	console := r.Group("/api/console", middleware.AdminAuthMiddleware(a.envCfg), func(c *gin.Context) {
		c.Request.Header.Set("x-api-key", a.envCfg.AccessKey())
		c.Request.Header.Del("Authorization")
		c.Request.Header.Del("x-goog-api-key")
		path, rawPath := c.Request.URL.Path, c.Request.URL.RawPath
		c.Request.URL.Path = strings.TrimPrefix(path, "/api/console")
		c.Request.URL.RawPath = strings.TrimPrefix(rawPath, "/api/console")
		defer func() { c.Request.URL.Path, c.Request.URL.RawPath = path, rawPath }()
		c.Next()
	})
	a.registerProxyHandlers(console)
}

func (a *app) registerProxyHandlers(proxy *gin.RouterGroup) {
	proxy.Use(common.BindProxyServices(proxycore.Services{
		Conversations: a.conversationRegistry, RequestLogs: a.requestLogStore, CacheKeepalive: a.cacheKeepalive, GeminiShadows: a.geminiShadows,
	}))
	// 实际发起模型调用的控制台操作也要记录用量。
	if a.usageLedger != nil {
		proxy.Use(func(c *gin.Context) {
			if a.usageLedger.Enabled() {
				c.Request = c.Request.WithContext(tokenusage.WithRecorder(c.Request.Context(), a.usageLedger.Record))
			}
			c.Next()
		})
	}
	search.Register(proxy, a.envCfg, a.cfgManager, a.requestLogStore)
	// 代理端点 - Messages API
	proxy.POST("/v1/messages", messages.Handler(a.envCfg, a.cfgManager, a.channelScheduler, a.contentSafetyPipeline))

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
	proxy.POST("/v1/embeddings", embeddings.WithLocal(a.envCfg, a.cfgManager, a.channelScheduler, a.localModels.Embed))
	// 代理端点 - Decisions API (独立协议)
	proxy.POST("/v1/decisions", decisions.Handler(a.envCfg, a.cfgManager, a.channelScheduler))

	// 代理端点 - Gemini API (原生协议)
	// 使用通配符捕获 model:action 格式，如 gemini-pro:generateContent
	// 路径格式：/v1beta/models/{model}:generateContent (Gemini 原生格式)
	proxy.POST("/v1beta/models/*modelAction", gemini.Handler(a.envCfg, a.cfgManager, a.channelScheduler, a.contentSafetyPipeline))
}
