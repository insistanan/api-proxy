package main

import (
	"net/http"

	apiproxy "insistanan/api-proxy"
	apiclients "insistanan/api-proxy/internal/api/clients"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/api/system"
	"insistanan/api-proxy/internal/infra/middleware"
)

// setupHTTP 集中装配 HTTP 中间件、管理路由、代理入口与静态资源。
func (a *app) setupHTTP() http.Handler {
	r := common.NewRouter()
	r.Use(middleware.FilteredLogger(a.infra.envCfg), middleware.Recovery, middleware.CORSMiddleware(a.infra.envCfg))
	r.Get("/health", system.HealthCheck(a.infra.envCfg, a.infra.cfgManager))
	a.setupProxyEndpoints(r)
	if !a.infra.envCfg.EnableWebUI {
		return r
	}

	r.Route("/api", func(api common.Router) {
		system.RegisterLoginRoutes(api, a.infra.envCfg, func() {
			apiclients.RefreshBuiltin(a.infra.envCfg, a.infra.cfgManager)
		})
		a.setupAdminAPI(api.With(middleware.AdminAuthMiddleware(a.infra.envCfg)))
		api.Route("/console", a.setupConsoleEndpoints)
	})
	admin := r.With(middleware.AdminAuthMiddleware(a.infra.envCfg))
	admin.Post("/admin/config/save", system.SaveConfigHandler(a.infra.cfgManager))
	if a.infra.envCfg.IsDevelopment() {
		admin.Get("/admin/dev/info", system.DevInfo(a.infra.envCfg, a.infra.cfgManager))
	}
	system.ServeFrontend(r, apiproxy.FrontendFS)

	return r
}
