package main

import (
	adminagentflow "insistanan/api-proxy/internal/api/admin/agentflow"
	adminforest "insistanan/api-proxy/internal/api/admin/forest"
	admininsights "insistanan/api-proxy/internal/api/admin/insights"
	adminmemo "insistanan/api-proxy/internal/api/admin/memo"
	adminprompts "insistanan/api-proxy/internal/api/admin/promptlibrary"
	adminusage "insistanan/api-proxy/internal/api/admin/usage"
	apiclients "insistanan/api-proxy/internal/api/clients"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// setupClientAPI 装配已迁入 api/clients 的入口，沿用管理路由组的鉴权。
func (a *app) setupClientAPI(apiGroup common.Router) {
	apiclients.RegisterPiAgentRoutes(apiGroup, a.clients.piAgentAPI)
	apiclients.RegisterPiRoamRoutes(apiGroup, a.clients.piRoamAPI)
	skillGroup := apiGroup.With(a.management.library.AfterWrite("Skills"))
	apiclients.RegisterSkillsRoutes(skillGroup, a.clients.skillsAPI)
	apiclients.RegisterBuiltin(skillGroup, a.clients.skillsAPI, a.infra.envCfg, a.infra.cfgManager)
	apiclients.RegisterTransfer(skillGroup, a.clients.skillsAPI, a.clients.mcpService)

	apiclients.RegisterLocalHistory(apiGroup, a.clients.localHistory)
	apiclients.RegisterPlugins(apiGroup, a.clients.pluginManager)
	apiGroup.Get("/tools/{tool}/version", apiclients.GetToolVersion())
	apiclients.RegisterSettings(apiGroup)
	apiGroup.Get("/settings/agent-prompt/{agent}", apiclients.GetAgentPrompt())
	apiGroup.Put("/settings/agent-prompt/{agent}", apiclients.SaveAgentPrompt())
	apiGroup.Post("/settings/agent-prompts/apply-all", apiclients.ApplyAgentPromptToAll())
	// MCP 仅在显式保存或开关时分发，沿用独立的服务和存储。
	mcpAPI := apiclients.NewMCPAPI(a.clients.mcpService)
	apiGroup.Get("/mcp", mcpAPI.List())
	apiGroup.Put("/mcp", mcpAPI.Save())
	apiGroup.Post("/mcp/toggle", mcpAPI.Toggle())
	translations := apiclients.NewSkillTranslationAPI(a.clients.skillsAPI, a.clients.skillTranslator, sensitive.RedactAuditText)
	apiGroup.Get("/skills/translation", common.Handle(translations.Status))
	apiGroup.Post("/skills/translation", common.Handle(translations.Start))
	apiGroup.Delete("/skills/translation/{taskId}", common.Handle(translations.Cancel))
}

// setupExperienceAPI 注册用量展示、森林、复盘与群聊，沿用管理鉴权。
func (a *app) setupExperienceAPI(apiGroup common.Router) {
	adminusage.Register(apiGroup, a.storage.usageLedger)
	adminforest.Register(apiGroup, a.management.forest)
	admininsights.Register(apiGroup, a.infra.cfgManager, a.insights.insightsStore, a.insights.insightsExtractor, a.insights.insightsService)
}

func (a *app) setupLibraryAPI(apiGroup common.Router) {
	adminprompts.Register(apiGroup.With(a.management.library.AfterWrite("提示词")), a.management.promptLibrary)
	adminagentflow.RegisterAdmin(apiGroup, a.management.agentFlowStore, a.listInstalledAgents, a.infra.cfgManager)
	adminmemo.Register(apiGroup.With(a.management.library.AfterWrite("备忘录")), a.management.memoStore)
}
