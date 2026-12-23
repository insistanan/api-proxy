package main

import (
	adminai "insistanan/api-proxy/internal/api/admin/ai"
	adminconversations "insistanan/api-proxy/internal/api/admin/conversations"
	adminlogs "insistanan/api-proxy/internal/api/admin/logs"
	admingate "insistanan/api-proxy/internal/api/admin/security"
	adminsettings "insistanan/api-proxy/internal/api/admin/settings"
	"insistanan/api-proxy/internal/api/channels"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/api/search"
	"insistanan/api-proxy/internal/api/system"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

// setupAdminAPI 注册 Web 管理界面 API 路由（/api 组）。
func (a *app) setupAdminAPI(apiGroup common.Router) {
	search.RegisterAdmin(apiGroup, a.infra.cfgManager, a.storage.requestLogStore)
	a.management.library.Register(apiGroup)
	apiGroup.Get("/ai/channels", adminai.Channels(a.safety.aiCaller))
	a.setupClientAPI(apiGroup)
	a.setupExperienceAPI(apiGroup)
	apiGroup.Get("/free-channels", channels.GetFreeChannels(a.infra.cfgManager))
	apiGroup.Put("/free-channels/kilo", channels.UpdateKiloFreeChannel(a.infra.cfgManager))
	apiGroup.Post("/free-channels/kilo/models/sync", channels.SyncKiloFreeModels(a.infra.cfgManager))
	apiGroup.Get("/request-logs", adminlogs.GetRequestLogs(a.storage.requestLogStore))
	apiGroup.Get("/request-stats", adminlogs.GetRequestStats(a.storage.logStore))
	apiGroup.Get("/log-calls", adminlogs.GetLogCalls(a.storage.logStore))
	apiGroup.Get("/log-call-attempts", adminlogs.GetLogCallAttempts(a.storage.logStore))
	channels.RegisterQuickTestRoutes(apiGroup, a.infra.cfgManager, a.management.quickTests)
	apiGroup.Post("/model-tests", channels.SaveModelTest(a.management.modelTests, a.infra.cfgManager))
	apiGroup.Get("/model-availability", channels.GetModelAvailability(a.storage.logStore, a.infra.cfgManager, a.management.modelTests))
	apiGroup.Get("/system-logs", adminlogs.GetSystemLogs(a.storage.logStore))
	apiGroup.Get("/system-logs/{requestId}", adminlogs.GetSystemLog(a.storage.logStore))
	apiGroup.Get("/log-conversations", adminlogs.GetLogConversations(a.storage.logStore, a.proxy.conversationRegistry))
	apiGroup.Get("/log-conversation-requests", adminlogs.GetLogConversationRequests(a.storage.logStore))
	apiGroup.Get("/log-context-overview", adminlogs.GetLogContextOverview(a.storage.logStore))
	apiGroup.Get("/runtime-logs", adminlogs.GetRuntimeLogs(a.storage.logStore))
	// 会话注册表由装配层直接注入，管理接口不通过调度器查找依赖。
	apiGroup.Get("/blocked-logs", adminlogs.GetBlockedLogs(a.safety.blockedStore, a.proxy.conversationRegistry))
	apiGroup.Get("/blocked-logs/{id}", adminlogs.GetBlockedLog(a.safety.blockedStore))
	apiGroup.Get("/blocked-logs/{id}/secrets", adminlogs.RevealBlockedLogSecrets(a.safety.blockedStore, a.safety.mappingStore))
	apiGroup.Post("/blocked-logs/allowlist", adminlogs.AddBlockedLogAllowlist(a.infra.cfgManager))
	apiGroup.Delete("/blocked-logs/{id}", adminlogs.DeleteBlockedLog(a.safety.blockedStore))
	apiGroup.Delete("/blocked-logs", adminlogs.ClearBlockedLogs(a.safety.blockedStore))
	apiGroup.Get("/logs/dates", adminlogs.ListLogDates(a.storage.logStore))
	apiGroup.Get("/logs/storage", adminlogs.GetLogStorageStatus(a.storage.logStore))
	apiGroup.Get("/metrics/storage", common.Handle(func(c *common.Context) {
		// 指标持久化始终启用，装配失败会让启动直接失败，这里不再有降级形态。
		c.JSON(200, map[string]any{"enabled": true, "queue": a.storage.metricsStore.QueueStatus()})
	}))
	apiGroup.Post("/logs/purge", adminlogs.PurgeLogs(a.storage.logStore))

	// 危险命令 AI 闸门（待确认列表 / 用户决定 / 会话级白黑名单）
	apiGroup.Get("/security/gate/channels", admingate.GetGateChannels(a.safety.cmdGate))
	apiGroup.Get("/security/gate/pending", admingate.GetGatePending(a.safety.cmdGate))
	apiGroup.Post("/security/gate/pending/{id}/decision", admingate.DecideGatePending(a.safety.cmdGate))
	apiGroup.Get("/security/gate/decisions", admingate.ListGateDecisions(a.safety.cmdGate))
	apiGroup.Post("/security/gate/decisions", admingate.AddGateDecision(a.safety.cmdGate))
	apiGroup.Delete("/security/gate/decisions/{conversationId}", admingate.RemoveGateDecisions(a.safety.cmdGate))

	a.setupChannelAdminAPI(apiGroup)

	// 本代理自身暴露的模型列表（客户端配置页按协议分组导入用，走 Web 鉴权而非代理鉴权）
	apiGroup.Get("/proxy-models", system.ProxyModelsHandler(a.infra.cfgManager))

	// 性能报告只读取画像，观测和选渠的依赖在装配层分开。
	apiGroup.Get("/performance/report", channels.GetChannelPerformanceReport(a.storage.profileManager))

	// 渠道级熔断器（查询 / 手动重置）
	apiGroup.Get("/circuit-breakers", channels.GetCircuitBreakers(a.proxy.channelScheduler))
	apiGroup.Post("/circuit-breakers/reset", channels.ResetCircuitBreaker(a.proxy.channelScheduler))

	// 对话与路由覆盖
	apiGroup.Get("/conversations/route-options", adminconversations.GetConversationRouteOptions(a.infra.cfgManager))
	// 会话注册表直接注入。
	apiGroup.Get("/conversations", adminconversations.ListConversations(a.proxy.conversationRegistry))
	apiGroup.Delete("/conversations", adminconversations.DeleteAllConversations(a.proxy.conversationRegistry, a.proxy.sessionManager, a.proxy.cacheKeepalive))
	apiGroup.Get("/conversations/{id}", adminconversations.GetConversation(a.proxy.conversationRegistry))
	apiGroup.Put("/conversations/{id}/name", adminconversations.SetConversationName(a.proxy.conversationRegistry))
	apiGroup.Delete("/conversations/{id}", adminconversations.DeleteConversation(a.proxy.conversationRegistry, a.proxy.sessionManager, a.proxy.cacheKeepalive))
	apiGroup.Put("/conversations/{id}/route", adminconversations.SetConversationRouteOverride(a.proxy.conversationRegistry, a.infra.cfgManager))
	apiGroup.Delete("/conversations/{id}/route", adminconversations.ClearConversationRouteOverride(a.proxy.conversationRegistry))

	// 管理界面设置
	apiGroup.Get("/settings/fuzzy-mode", adminsettings.GetFuzzyMode(a.infra.cfgManager))
	apiGroup.Put("/settings/fuzzy-mode", adminsettings.SetFuzzyMode(a.infra.cfgManager))
	apiGroup.Get("/settings/circuit-breaker", adminsettings.GetCircuitBreaker(a.infra.cfgManager))
	apiGroup.Put("/settings/circuit-breaker", adminsettings.SetCircuitBreaker(a.infra.cfgManager))
	apiGroup.Get("/settings/export", adminsettings.ExportConfig(a.infra.cfgManager))
	apiGroup.Post("/settings/import", adminsettings.ImportConfig(a.infra.cfgManager, a.clients.skillsAPI, a.wakeSchedules))
	apiGroup.Get("/settings/model-suggestions", adminsettings.GetModelSuggestions(a.management.modelSuggestions))
	apiGroup.Put("/settings/model-suggestions", adminsettings.SaveModelSuggestions(a.management.modelSuggestions))
	apiGroup.Get("/settings/schedules", adminsettings.GetSchedules(a.infra.cfgManager))
	apiGroup.Put("/settings/schedules", adminsettings.UpdateSchedules(a.infra.cfgManager, a.wakeSchedules))
	apiGroup.Get("/settings/schedules/fingerprint-status", common.Handle(a.getFingerprintScheduleStatus))
	apiGroup.Get("/settings", adminsettings.GetSettings(a.infra.cfgManager))
	apiGroup.Put("/settings", adminsettings.UpdateSettings(a.infra.cfgManager, a.clients.skillsAPI))
	apiGroup.Post("/upstream/models", channels.DiscoverUpstreamModels(a.infra.cfgManager))
	apiGroup.Post("/upstream/cooldown/skip", channels.SkipUpstreamCooldown(a.infra.cfgManager))
	apiGroup.Post("/upstream/latency", channels.ProbeUpstreamURL(a.infra.cfgManager))
	apiGroup.Get("/settings/client-disguise", adminsettings.GetClientDisguise(a.infra.cfgManager, a.clients.disguiseSyncer))
	apiGroup.Post("/settings/client-disguise/sync", adminsettings.RefreshClientDisguise(a.clients.disguiseSyncer))
	apiGroup.Put("/settings/client-disguise", adminsettings.SetClientDisguise(a.infra.cfgManager))

	a.setupLibraryAPI(apiGroup)
}

// setupChannelAdminAPI 装配各协议渠道管理路由，沿用调用方路由组的鉴权。
func (a *app) setupChannelAdminAPI(apiGroup common.Router) {
	apiGroup.Get("/channels/{id}/cache-keepalive", channels.GetCacheKeepalive(a.infra.cfgManager, a.proxy.cacheKeepalive))
	apiGroup.Post("/channels/{id}/cache-keepalive/stop", channels.StopCacheKeepalive(a.infra.cfgManager, a.proxy.cacheKeepalive))
	a.initFingerprintJobs()
	channels.RegisterModelFingerprintRoutes(apiGroup, a.management.fingerprintService, a.management.fingerprintJobs)
	channelDeps := channels.ChannelRouteDeps{
		Cfg:       a.infra.cfgManager,
		Scheduler: a.proxy.channelScheduler,
		MetricsByKind: func(kind scheduler.ChannelKind) *metrics.MetricsManager {
			return a.storage.metricsByKind[kind]
		},
		LogStoreByKind: a.proxy.channelScheduler.GetChannelLogStore,
	}

	// 四个会话协议共享的公用图片理解池，带每条渠道自身的 kind。
	apiGroup.Get("/vision-channels", channels.GetVisionChannels(a.infra.cfgManager))

	for _, kind := range scheduler.ChannelKinds() {
		opts := channels.ChannelRouteOptions{
			LoadBalance: true,
			Dashboard:   channels.GetChannelDashboard(a.infra.cfgManager, a.proxy.channelScheduler, a.proxy.cacheKeepalive, kind),
		}
		if kind == scheduler.ChannelKindMessages {
			opts.SchedulerStats = channels.GetSchedulerStats(a.proxy.channelScheduler)
		}
		channels.RegisterChannelRoutes(apiGroup, kind, channelDeps, opts)
	}
}
