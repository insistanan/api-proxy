package main

import (
	"github.com/gin-gonic/gin"
	adminforest "insistanan/api-proxy/internal/api/admin/forest"
	admininsights "insistanan/api-proxy/internal/api/admin/insights"
	adminprompts "insistanan/api-proxy/internal/api/admin/promptlibrary"
	adminusage "insistanan/api-proxy/internal/api/admin/usage"
	apiclients "insistanan/api-proxy/internal/api/clients"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// setupClientAPI 装配已迁入 api/clients 的入口，沿用管理路由组的鉴权。
func (a *app) setupClientAPI(apiGroup *gin.RouterGroup) {
	piAPI := apiclients.NewPiAgentAPI(a.piAgentAPI)
	skillsAPI := apiclients.NewSkillsAPI(a.skillsAPI)
	// pi-agent 配置管理（沿用 apiGroup 的统一鉴权）
	apiGroup.GET("/settings/pi-agent", piAPI.Status())
	apiGroup.GET("/settings/pi-agent/providers", piAPI.ListProviders())
	apiGroup.POST("/settings/pi-agent/providers", piAPI.CreateProvider())
	apiGroup.GET("/settings/pi-agent/providers/:id", piAPI.GetProvider())
	apiGroup.PUT("/settings/pi-agent/providers/:id", piAPI.UpdateProvider())
	apiGroup.DELETE("/settings/pi-agent/providers/:id", piAPI.DeleteProvider())
	apiGroup.POST("/settings/pi-agent/validate", piAPI.ValidateProvider())
	apiGroup.POST("/settings/pi-agent/providers/:id/discover-models", piAPI.DiscoverModels())
	apiGroup.POST("/settings/pi-agent/providers/:id/test", piAPI.TestProvider())
	apiGroup.GET("/settings/pi-agent/model-settings", piAPI.GetModelSettings())
	apiGroup.PATCH("/settings/pi-agent/model-settings", piAPI.UpdateModelSettings())
	apiGroup.GET("/skills", skillsAPI.List())
	apiGroup.POST("/skills/content", skillsAPI.GetContent())
	apiGroup.POST("/skills/backup/latest", skillsAPI.GetLatestBackup())
	apiGroup.POST("/skills/note", skillsAPI.UpdateNote())
	apiGroup.POST("/skills/group", skillsAPI.SetGroup())
	apiGroup.POST("/skills/consolidate", skillsAPI.Consolidate())
	apiGroup.POST("/skills/archive", skillsAPI.Archive())
	apiGroup.POST("/skills/import", skillsAPI.Import())
	apiGroup.GET("/skills/search", skillsAPI.Search())
	apiGroup.POST("/skills/remote/inspect", skillsAPI.InspectRemote())
	apiGroup.POST("/skills/remote/install", skillsAPI.InstallRemote())
	apiGroup.POST("/skills/updates/check", skillsAPI.CheckUpdates())
	apiGroup.POST("/skills/updates/apply", skillsAPI.ApplyUpdate())
	apiGroup.POST("/skills/copy", skillsAPI.Copy())
	apiGroup.POST("/skills/toggle", skillsAPI.Toggle())
	apiGroup.POST("/skills/sync", skillsAPI.Sync())
	apiGroup.DELETE("/skills", skillsAPI.Delete())
	apiGroup.POST("/skills/backup", skillsAPI.Backup())

	apiclients.RegisterLocalHistory(apiGroup, a.localHistory)
	apiclients.RegisterPlugins(apiGroup, a.pluginManager)
	apiGroup.GET("/tools/:tool/version", apiclients.GetToolVersion())
	apiGroup.GET("/settings/antigravity", apiclients.GetAntigravitySettings())
	apiGroup.PUT("/settings/antigravity", apiclients.SaveAntigravitySettings())
	apiGroup.GET("/settings/opencode", apiclients.GetOpenCodeConfig())
	apiGroup.PUT("/settings/opencode", apiclients.SaveOpenCodeConfig())
	apiGroup.GET("/settings/claude-code", apiclients.GetClaudeCodeSettings())
	apiGroup.PUT("/settings/claude-code", apiclients.SaveClaudeCodeSettings())
	apiGroup.GET("/settings/codex", apiclients.GetCodexSettings())
	apiGroup.PUT("/settings/codex", apiclients.SaveCodexSettings())
	apiGroup.PUT("/settings/codex/model-catalog", apiclients.SaveCodexModelCatalog())
	apiGroup.GET("/settings/dsh", apiclients.GetDSHSettings())
	apiGroup.PUT("/settings/dsh", apiclients.SaveDSHSettings())
	apiGroup.GET("/settings/agent-prompt/:agent", apiclients.GetAgentPrompt())
	apiGroup.PUT("/settings/agent-prompt/:agent", apiclients.SaveAgentPrompt())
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

func (a *app) setupExtensionsGitAPI(apiGroup *gin.RouterGroup) {
	adminprompts.Register(apiGroup, a.promptLibrary)
	// 项目 Skills 目录 Git 同步
	apiGroup.GET("/extensions/git/status", a.extensionsGitAPI.Status())
	apiGroup.POST("/extensions/git/init", a.extensionsGitAPI.Init())
	apiGroup.POST("/extensions/git/clone", a.extensionsGitAPI.Clone())
	apiGroup.POST("/extensions/git/pull", a.extensionsGitAPI.Pull())
	apiGroup.POST("/extensions/git/push", a.extensionsGitAPI.Push())
}
