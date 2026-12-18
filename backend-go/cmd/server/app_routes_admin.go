package main

import (
	"github.com/gin-gonic/gin"
	adminai "insistanan/api-proxy/internal/api/admin/ai"
	adminconversations "insistanan/api-proxy/internal/api/admin/conversations"
	adminlogs "insistanan/api-proxy/internal/api/admin/logs"
	admingate "insistanan/api-proxy/internal/api/admin/security"
	adminsettings "insistanan/api-proxy/internal/api/admin/settings"
	"insistanan/api-proxy/internal/api/channels"
	"insistanan/api-proxy/internal/api/search"
	"insistanan/api-proxy/internal/api/system"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

// setupAdminAPI 注册 Web 管理界面 API 路由（/api 组）。
func (a *app) setupAdminAPI(apiGroup *gin.RouterGroup) {
	search.RegisterAdmin(apiGroup, a.cfgManager, a.requestLogStore)
	a.library.Register(apiGroup)
	apiGroup.GET("/ai/channels", adminai.Channels(a.aiCaller))
	a.setupClientAPI(apiGroup)
	a.setupExperienceAPI(apiGroup)
	apiGroup.GET("/free-channels", channels.GetFreeChannels(a.cfgManager))
	apiGroup.PUT("/free-channels/kilo", channels.UpdateKiloFreeChannel(a.cfgManager))
	apiGroup.POST("/free-channels/kilo/models/sync", channels.SyncKiloFreeModels(a.cfgManager))
	apiGroup.GET("/request-logs", adminlogs.GetRequestLogs(a.requestLogStore))
	apiGroup.GET("/request-stats", adminlogs.GetRequestStats(a.logStore))
	apiGroup.GET("/log-calls", adminlogs.GetLogCalls(a.logStore))
	apiGroup.GET("/log-call-attempts", adminlogs.GetLogCallAttempts(a.logStore))
	channels.RegisterQuickTestRoutes(apiGroup, a.cfgManager, a.quickTests)
	apiGroup.POST("/model-tests", channels.SaveModelTest(a.modelTests, a.cfgManager))
	apiGroup.GET("/model-availability", channels.GetModelAvailability(a.logStore, a.cfgManager, a.modelTests))
	apiGroup.GET("/system-logs", adminlogs.GetSystemLogs(a.logStore))
	apiGroup.GET("/system-logs/:requestId", adminlogs.GetSystemLog(a.logStore))
	apiGroup.GET("/log-conversations", adminlogs.GetLogConversations(a.logStore, a.conversationRegistry))
	apiGroup.GET("/log-conversation-requests", adminlogs.GetLogConversationRequests(a.logStore))
	apiGroup.GET("/log-context-overview", adminlogs.GetLogContextOverview(a.logStore))
	apiGroup.GET("/runtime-logs", adminlogs.GetRuntimeLogs(a.logStore))
	// 会话注册表由装配层直接注入，管理接口不通过调度器查找依赖。
	apiGroup.GET("/blocked-logs", adminlogs.GetBlockedLogs(a.blockedStore, a.conversationRegistry))
	apiGroup.GET("/blocked-logs/:id", adminlogs.GetBlockedLog(a.blockedStore))
	apiGroup.GET("/blocked-logs/:id/secrets", adminlogs.RevealBlockedLogSecrets(a.blockedStore, a.mappingStore))
	apiGroup.POST("/blocked-logs/allowlist", adminlogs.AddBlockedLogAllowlist(a.cfgManager))
	apiGroup.DELETE("/blocked-logs/:id", adminlogs.DeleteBlockedLog(a.blockedStore))
	apiGroup.DELETE("/blocked-logs", adminlogs.ClearBlockedLogs(a.blockedStore))
	apiGroup.GET("/logs/dates", adminlogs.ListLogDates(a.logStore))
	apiGroup.GET("/logs/storage", adminlogs.GetLogStorageStatus(a.logStore))
	apiGroup.GET("/metrics/storage", func(c *gin.Context) {
		// 指标持久化始终启用，装配失败会让启动直接失败，这里不再有降级形态。
		c.JSON(200, gin.H{"enabled": true, "queue": a.metricsStore.QueueStatus()})
	})
	apiGroup.POST("/logs/purge", adminlogs.PurgeLogs(a.logStore))

	// 危险命令 AI 闸门（待确认列表 / 用户决定 / 会话级白黑名单）
	apiGroup.GET("/security/gate/channels", admingate.GetGateChannels(a.cmdGate))
	apiGroup.GET("/security/gate/pending", admingate.GetGatePending(a.cmdGate))
	apiGroup.POST("/security/gate/pending/:id/decision", admingate.DecideGatePending(a.cmdGate))
	apiGroup.GET("/security/gate/decisions", admingate.ListGateDecisions(a.cmdGate))
	apiGroup.POST("/security/gate/decisions", admingate.AddGateDecision(a.cmdGate))
	apiGroup.DELETE("/security/gate/decisions/:conversationId", admingate.RemoveGateDecisions(a.cmdGate))

	a.setupChannelAdminAPI(apiGroup)

	// 本代理自身暴露的模型列表（客户端配置页按协议分组导入用，走 Web 鉴权而非代理鉴权）
	apiGroup.GET("/proxy-models", system.ProxyModelsHandler(a.cfgManager))

	// 性能报告只读取画像，观测和选渠的依赖在装配层分开。
	apiGroup.GET("/performance/report", channels.GetChannelPerformanceReport(a.profileManager))

	// 渠道级熔断器（查询 / 手动重置）
	apiGroup.GET("/circuit-breakers", channels.GetCircuitBreakers(a.channelScheduler))
	apiGroup.POST("/circuit-breakers/reset", channels.ResetCircuitBreaker(a.channelScheduler))

	// 对话与路由覆盖
	apiGroup.GET("/conversations/route-options", adminconversations.GetConversationRouteOptions(a.cfgManager))
	// 会话注册表直接注入。
	apiGroup.GET("/conversations", adminconversations.ListConversations(a.conversationRegistry))
	apiGroup.DELETE("/conversations", adminconversations.DeleteAllConversations(a.conversationRegistry, a.sessionManager, a.cacheKeepalive))
	apiGroup.GET("/conversations/:id", adminconversations.GetConversation(a.conversationRegistry))
	apiGroup.PUT("/conversations/:id/name", adminconversations.SetConversationName(a.conversationRegistry))
	apiGroup.DELETE("/conversations/:id", adminconversations.DeleteConversation(a.conversationRegistry, a.sessionManager, a.cacheKeepalive))
	apiGroup.PUT("/conversations/:id/route", adminconversations.SetConversationRouteOverride(a.conversationRegistry, a.cfgManager))
	apiGroup.DELETE("/conversations/:id/route", adminconversations.ClearConversationRouteOverride(a.conversationRegistry))

	// 管理界面设置
	apiGroup.GET("/settings/fuzzy-mode", adminsettings.GetFuzzyMode(a.cfgManager))
	apiGroup.PUT("/settings/fuzzy-mode", adminsettings.SetFuzzyMode(a.cfgManager))
	apiGroup.GET("/settings/circuit-breaker", adminsettings.GetCircuitBreaker(a.cfgManager))
	apiGroup.PUT("/settings/circuit-breaker", adminsettings.SetCircuitBreaker(a.cfgManager))
	apiGroup.GET("/settings/export", adminsettings.ExportConfig(a.cfgManager))
	apiGroup.POST("/settings/import", adminsettings.ImportConfig(a.cfgManager, a.skillsAPI, a.wakeSchedules))
	apiGroup.GET("/settings/model-suggestions", adminsettings.GetModelSuggestions(a.modelSuggestions))
	apiGroup.PUT("/settings/model-suggestions", adminsettings.SaveModelSuggestions(a.modelSuggestions))
	apiGroup.GET("/settings/schedules", adminsettings.GetSchedules(a.cfgManager))
	apiGroup.PUT("/settings/schedules", adminsettings.UpdateSchedules(a.cfgManager, a.wakeSchedules))
	apiGroup.GET("/settings/schedules/fingerprint-status", a.getFingerprintScheduleStatus)
	apiGroup.GET("/settings", adminsettings.GetSettings(a.cfgManager))
	apiGroup.PUT("/settings", adminsettings.UpdateSettings(a.cfgManager, a.skillsAPI))
	apiGroup.POST("/upstream/models", channels.DiscoverUpstreamModels(a.cfgManager))
	apiGroup.POST("/upstream/cooldown/skip", channels.SkipUpstreamCooldown(a.cfgManager))
	apiGroup.POST("/upstream/latency", channels.ProbeUpstreamURL(a.cfgManager))
	apiGroup.GET("/settings/client-disguise", adminsettings.GetClientDisguise(a.cfgManager, a.disguiseSyncer))
	apiGroup.POST("/settings/client-disguise/sync", adminsettings.RefreshClientDisguise(a.disguiseSyncer))
	apiGroup.PUT("/settings/client-disguise", adminsettings.SetClientDisguise(a.cfgManager))

	a.setupLibraryAPI(apiGroup)
}

// setupChannelAdminAPI 装配各协议渠道管理路由，沿用调用方路由组的鉴权。
func (a *app) setupChannelAdminAPI(apiGroup *gin.RouterGroup) {
	apiGroup.GET("/channels/:id/cache-keepalive", channels.GetCacheKeepalive(a.cfgManager, a.cacheKeepalive))
	apiGroup.POST("/channels/:id/cache-keepalive/stop", channels.StopCacheKeepalive(a.cfgManager, a.cacheKeepalive))
	a.initFingerprintJobs()
	channels.RegisterModelFingerprintRoutes(apiGroup, a.fingerprintService, a.fingerprintJobs)
	channelDeps := channels.ChannelRouteDeps{
		Cfg:       a.cfgManager,
		Scheduler: a.channelScheduler,
		MetricsByKind: func(kind scheduler.ChannelKind) *metrics.MetricsManager {
			return a.metricsByKind[kind]
		},
		LogStoreByKind: a.channelScheduler.GetChannelLogStore,
	}

	// 四个会话协议共享的公用图片理解池，带每条渠道自身的 kind。
	apiGroup.GET("/vision-channels", channels.GetVisionChannels(a.cfgManager))

	for _, kind := range scheduler.ChannelKinds() {
		opts := channels.ChannelRouteOptions{
			LoadBalance: true,
			Dashboard:   channels.GetChannelDashboard(a.cfgManager, a.channelScheduler, a.cacheKeepalive, kind),
		}
		if kind == scheduler.ChannelKindMessages {
			opts.SchedulerStats = channels.GetSchedulerStats(a.channelScheduler)
		}
		channels.RegisterChannelRoutes(apiGroup, kind, channelDeps, opts)
	}
}
