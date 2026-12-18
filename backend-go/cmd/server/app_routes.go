package main

import (
	"github.com/gin-gonic/gin"

	apiproxy "insistanan/api-proxy"
	apiclients "insistanan/api-proxy/internal/api/clients"
	"insistanan/api-proxy/internal/api/system"
	"insistanan/api-proxy/internal/infra/middleware"
)

// setupHTTP 集中装配 HTTP 中间件、管理路由、代理入口与静态资源。
func (a *app) setupHTTP() *gin.Engine {
	// 设置 Gin 模式
	if a.envCfg.IsProduction() {
		gin.SetMode(gin.ReleaseMode)
	}

	// 创建路由器。QuietPollingLogs 由日志级别决定，FilteredLogger 据此过滤轮询访问日志。
	r := gin.New()
	r.Use(middleware.ReleaseRequestData())
	r.Use(middleware.FilteredLogger(a.envCfg))
	r.Use(gin.Recovery())

	// 配置 CORS
	r.Use(middleware.CORSMiddleware(a.envCfg))

	// Web UI 访问控制中间件
	r.Use(middleware.WebAuthMiddleware(a.envCfg, a.cfgManager))

	// 健康检查端点（固定路径 /health，与 Dockerfile HEALTHCHECK 保持一致）
	r.GET("/health", system.HealthCheck(a.envCfg, a.cfgManager))

	system.RegisterLoginRoutes(r, a.envCfg, func() {
		apiclients.RefreshOfficial(a.envCfg, a.cfgManager)
	})

	// 管理端点显式绑定管理鉴权，不依赖 WebAuthMiddleware 的路径判断。
	adminGroup := r.Group("/admin", middleware.AdminAuthMiddleware(a.envCfg))
	// 配置保存端点
	adminGroup.POST("/config/save", system.SaveConfigHandler(a.cfgManager))

	// 开发信息端点
	if a.envCfg.IsDevelopment() {
		adminGroup.GET("/dev/info", system.DevInfo(a.envCfg, a.cfgManager))
	}

	// Web 管理界面 API 路由（管理鉴权在路由组上显式绑定）
	apiGroup := r.Group("/api", middleware.AdminAuthMiddleware(a.envCfg))
	a.setupAdminAPI(apiGroup)

	// 各协议代理端点
	a.setupProxyEndpoints(r)

	// 静态文件服务 (嵌入的前端)
	if a.envCfg.EnableWebUI {
		system.ServeFrontend(r, apiproxy.FrontendFS)
	} else {
		// 纯 API 模式
		r.GET("/", func(c *gin.Context) {
			c.JSON(200, gin.H{
				"name":    "API Proxy",
				"mode":    "API Only",
				"version": Version,
				"endpoints": gin.H{
					"chat":       "/v1/chat/completions",
					"config":     "/admin/config/save",
					"decisions":  "/v1/decisions",
					"embeddings": "/v1/embeddings",
					"gemini":     "/v1beta/models/*modelAction",
					"health":     "/health",
					"images":     "/v1/images/generations",
					"messages":   "/v1/messages",
					"responses":  "/v1/responses",
				},
				"message": "Web界面已禁用，此服务器运行在纯API模式下",
			})
		})
	}

	return r
}
