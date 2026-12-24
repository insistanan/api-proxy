package main

import (
	"net/http"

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
func (a *app) setupProxyEndpoints(r common.Router) {
	modelapi.RegisterRoutes(r, a.infra.envCfg, a.infra.cfgManager)
	apiclients.RegisterBuiltinProxyConfig(r, a.infra.envCfg, a.infra.cfgManager)
	r.Post("/v1/messages/count_tokens", messages.CountTokensHandler(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler))
	a.registerProxyHandlers(r)
}

func (a *app) setupConsoleEndpoints(r common.Router) {
	// 浏览器调用先验证登录密码，再由服务端注入代理凭据；外部代理入口只接受 API 密钥。
	console := r.With(middleware.AdminAuthMiddleware(a.infra.envCfg), func(next http.Handler) http.Handler {
		return http.StripPrefix("/api/console", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			req.Header = req.Header.Clone()
			req.Header.Set("x-api-key", a.infra.envCfg.AccessKey())
			req.Header.Del("Authorization")
			req.Header.Del("x-goog-api-key")
			next.ServeHTTP(w, req)
		}))
	})
	a.registerProxyHandlers(console)
}

func (a *app) registerProxyHandlers(proxy common.Router) {
	proxy = proxy.With(common.BindProxyServices(proxycore.Services{
		Conversations: a.proxy.conversationRegistry, RequestLogs: a.storage.requestLogStore, CacheKeepalive: a.proxy.cacheKeepalive, GeminiShadows: a.proxy.geminiShadows, ReasoningCache: a.proxy.reasoningCache,
	}))
	// 实际发起模型调用的控制台操作也要记录用量。
	if ledger := a.storage.usageLedger; ledger != nil {
		proxy = proxy.With(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if ledger.Enabled() {
					r = r.WithContext(tokenusage.WithRecorder(r.Context(), ledger.Record))
				}
				next.ServeHTTP(w, r)
			})
		})
	}
	search.Register(proxy, a.infra.envCfg, a.infra.cfgManager, a.storage.requestLogStore)
	// 代理端点 - Messages API
	proxy.Post("/v1/messages", messages.Handler(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler, a.safety.contentSafetyPipeline))

	// 代理端点 - Responses API
	proxy.Post("/v1/responses", responses.Handler(a.infra.envCfg, a.infra.cfgManager, a.proxy.sessionManager, a.proxy.channelScheduler, a.safety.contentSafetyPipeline))
	proxy.Post("/v1/responses/compact", responses.CompactHandler(a.infra.envCfg, a.infra.cfgManager, a.proxy.sessionManager, a.proxy.channelScheduler, a.safety.contentSafetyPipeline))

	// 代理端点 - Chat Completions API (OpenAI-compatible 原生协议)
	proxy.Post("/v1/chat/completions", chat.Handler(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler, a.safety.contentSafetyPipeline))
	// 代理端点 - Images API (OpenAI-compatible 独立协议)
	proxy.Post("/v1/images/generations", images.Handler(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler, "/images/generations", a.safety.contentSafetyPipeline))
	proxy.Post("/v1/images/edits", images.Handler(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler, "/images/edits", a.safety.contentSafetyPipeline))
	proxy.Post("/v1/images/variations", images.Handler(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler, "/images/variations", a.safety.contentSafetyPipeline))

	// 代理端点 - Embeddings API (OpenAI-compatible 独立协议)
	proxy.Post("/v1/embeddings", embeddings.WithLocal(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler, a.management.localModels.Embed))
	// 代理端点 - Decisions API (独立协议)
	proxy.Post("/v1/decisions", decisions.Handler(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler))

	// 代理端点 - Gemini API (原生协议)
	// 使用通配符捕获 model:action 格式，如 gemini-pro:generateContent
	// 路径格式：/v1beta/models/{model}:generateContent (Gemini 原生格式)
	proxy.Post("/v1beta/models/*", gemini.Handler(a.infra.envCfg, a.infra.cfgManager, a.proxy.channelScheduler, a.safety.contentSafetyPipeline))
}
