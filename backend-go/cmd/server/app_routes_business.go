package main

import (
	"github.com/gin-gonic/gin"
	adminagentflow "insistanan/api-proxy/internal/api/admin/agentflow"
	adminforest "insistanan/api-proxy/internal/api/admin/forest"
	admininsights "insistanan/api-proxy/internal/api/admin/insights"
	adminmemo "insistanan/api-proxy/internal/api/admin/memo"
	adminprompts "insistanan/api-proxy/internal/api/admin/promptlibrary"
	adminusage "insistanan/api-proxy/internal/api/admin/usage"
	apiclients "insistanan/api-proxy/internal/api/clients"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// setupClientAPI 装配已迁入 api/clients 的入口，沿用管理路由组的鉴权。
func (a *app) setupClientAPI(apiGroup *gin.RouterGroup) {
	apiclients.RegisterPiAgentRoutes(apiGroup, a.piAgentAPI)
	skillGroup := apiGroup.Group("", a.library.AfterWrite("Skills"))
	apiclients.RegisterSkillsRoutes(skillGroup, a.skillsAPI)
	apiclients.RegisterBuiltin(skillGroup, a.skillsAPI, a.envCfg, a.cfgManager)
	apiclients.RegisterTransfer(skillGroup, a.skillsAPI, a.mcpService)

	apiclients.RegisterLocalHistory(apiGroup, a.localHistory)
	apiclients.RegisterPlugins(apiGroup, a.pluginManager)
	apiGroup.GET("/tools/:tool/version", apiclients.GetToolVersion())
	apiclients.RegisterSettings(apiGroup)
	apiGroup.GET("/settings/agent-prompt/:agent", apiclients.GetAgentPrompt())
	apiGroup.PUT("/settings/agent-prompt/:agent", apiclients.SaveAgentPrompt())
	apiGroup.POST("/settings/agent-prompts/apply-all", apiclients.ApplyAgentPromptToAll())
	// MCP 仅在显式保存或开关时分发，沿用独立的服务和存储。
	mcpAPI := apiclients.NewMCPAPI(a.mcpService)
	apiGroup.GET("/mcp", mcpAPI.List())
	apiGroup.PUT("/mcp", mcpAPI.Save())
	apiGroup.POST("/mcp/toggle", mcpAPI.Toggle())
	translations := apiclients.NewSkillTranslationAPI(a.skillsAPI, a.skillTranslator, sensitive.RedactAuditText)
	apiGroup.GET("/skills/translation", translations.Status)
	apiGroup.POST("/skills/translation", translations.Start)
	apiGroup.DELETE("/skills/translation/:taskId", translations.Cancel)
}

// setupExperienceAPI 注册用量展示、森林、复盘与群聊，沿用管理鉴权。
func (a *app) setupExperienceAPI(apiGroup *gin.RouterGroup) {
	adminusage.Register(apiGroup, a.usageLedger)
	adminforest.Register(apiGroup, a.forest)
	admininsights.Register(apiGroup, a.cfgManager, a.insightsStore, a.insightsExtractor, a.insightsService)
}

func (a *app) setupLibraryAPI(apiGroup *gin.RouterGroup) {
	adminprompts.Register(apiGroup.Group("", a.library.AfterWrite("提示词")), a.promptLibrary)
	adminagentflow.RegisterAdmin(apiGroup, a.agentFlowStore, a.listInstalledAgents)
	adminmemo.Register(apiGroup.Group("", a.library.AfterWrite("备忘录")), a.memoStore)
}
