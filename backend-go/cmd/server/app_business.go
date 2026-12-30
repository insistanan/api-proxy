package main

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	apiclients "insistanan/api-proxy/internal/api/clients"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/history"
	"insistanan/api-proxy/internal/clients/plugins"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/agentflow"
	"insistanan/api-proxy/internal/management/forest"
	"insistanan/api-proxy/internal/management/memo"
	"insistanan/api-proxy/internal/management/modelsuggestions"
	"insistanan/api-proxy/internal/management/promptlibrary"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/storage/usageledger"
)

func (a *app) initUsageJournal() {
	const ledgerPath = ".config/usage-ledger.db"
	ledger, ledgerErr := usageledger.Open(ledgerPath)
	if ledgerErr != nil {
		slog.Error("[UsageLedger-Open] 用量账本不可用", "error", ledgerErr)
		if err := usageledger.MarkUnavailable(ledgerPath, time.Now()); err != nil {
			slog.Error("[UsageLedger-Open] 保存用量停写标记失败", "error", err)
		}
	} else {
		a.storage.usageLedger = ledger
		a.registerCleanup("用量账本", ledger.Close)
		forestStore, forestErr := forest.Open(".config/forest.db", ledger,
			func() time.Duration {
				return time.Duration(a.infra.cfgManager.GetScheduleSettings().ForestSyncSeconds) * time.Second
			},
		)
		if forestErr != nil {
			slog.Error("[Forest-Open] 个人森林不可用", "error", forestErr)
		} else {
			a.management.forest = forestStore
			a.registerWorker("个人森林", forestStore.Close)
		}
	}
}

func (a *app) initModelSuggestions() {
	modelSuggestions, err := modelsuggestions.Open(context.Background(), ".config/model-suggestions.db")
	if err != nil {
		slog.Error("[ModelSuggestions-Open] 模型建议不可用", "error", err)
		return
	}
	a.management.modelSuggestions = modelSuggestions
	a.registerCleanup("模型建议存储", modelSuggestions.Close)
}

func (a *app) initPromptLibrary(path string) {
	store, err := promptlibrary.Open(context.Background(), path)
	if err != nil {
		slog.Error("[PromptLibrary-Open] 提示词库不可用", "error", err)
		return
	}
	a.management.promptLibrary = store
	a.registerCleanup("提示词库", store.Close)
}

func (a *app) initAgentFlow() {
	store, err := agentflow.OpenLocal(context.Background())
	if err != nil {
		slog.Error("[AgentFlow-Open] 智能体编排不可用", "error", err)
		return
	}
	a.management.agentFlowStore = store
	a.registerCleanup("智能体编排", store.Close)
}

func (a *app) resolveAgentDriver(ctx context.Context, client string) (agentflow.AgentDriver, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolve := a.management.agentDrivers[client]
	if resolve == nil {
		return nil, fmt.Errorf("%s 暂无可用的受管执行驱动", client)
	}
	driver, err := resolve(ctx)
	if err != nil {
		return nil, err
	}
	if driver == nil || driver.ID() != client || driver.Scope() == "" {
		return nil, fmt.Errorf("%s 无法确认受管执行实例", client)
	}
	return driver, nil
}

func (a *app) checkAgentSkill(ctx context.Context, client string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if client == "dsh" || client == "pi-roam" {
		driver, err := a.resolveAgentDriver(ctx, client)
		if err != nil {
			return err
		}
		if check, ok := driver.(interface{ Ready(context.Context) error }); ok {
			return check.Ready(ctx)
		}
		return nil
	}
	_, err := a.clients.skillsAPI.AgentSkillScripts(client)
	return err
}

func (a *app) listInstalledAgents(ctx context.Context, force bool) []agentflow.InstalledAgent {
	raw := clients.ListInstalledAgentCatalog(ctx, a.clients.piAgentAPI, force)
	result := make([]agentflow.InstalledAgent, 0, len(raw))
	for _, item := range raw {
		result = append(result, a.installedAgent(ctx, item))
	}
	return result
}

func (a *app) installedAgent(ctx context.Context, item clients.AgentCatalogEntry) agentflow.InstalledAgent {
	models := make([]agentflow.AgentModelOption, 0, len(item.Models))
	for _, m := range item.Models {
		models = append(models, agentflow.AgentModelOption{
			ID:             m.ID,
			Name:           m.Name,
			ThinkingLevels: m.ThinkingLevels,
		})
	}
	var skillError string
	if item.Installed {
		if _, err := a.resolveAgentDriver(ctx, item.ID); err != nil {
			skillError = err.Error()
		} else if err := a.checkAgentSkill(ctx, item.ID); err != nil {
			skillError = err.Error()
		}
	}
	return agentflow.InstalledAgent{
		Managed:              item.Installed && skillError == "",
		SkillError:           skillError,
		ID:                   item.ID,
		DisplayName:          item.DisplayName,
		Installed:            item.Installed,
		Version:              item.Version,
		VersionError:         item.VersionError,
		ConfigError:          item.ConfigError,
		DefaultModel:         item.DefaultModel,
		DefaultThinkingLevel: item.DefaultThinkingLevel,
		ThinkingLevels:       item.ThinkingLevels,
		Models:               models,
	}
}

func (a *app) initMemo() {
	root, err := config.WorkspaceRoot()
	if err != nil {
		slog.Error("[Memo-Open] 解析备忘录附件目录失败", "error", err)
		return
	}
	store, err := memo.Open(context.Background(), ".config/memo.db", filepath.Join(root, "Memo"))
	if err != nil {
		slog.Error("[Memo-Open] 备忘录不可用", "error", err)
		return
	}
	a.management.memoStore = store
	a.registerCleanup("备忘录", store.Close)
}

func (a *app) initClients(gateCaller *llmgate.Caller) error {
	var err error
	a.clients.localHistory = history.New()
	a.clients.mcpService = clients.NewMCPService(".config/mcp.json")
	a.clients.pluginManager = clients.NewPluginManager(plugins.New(a.infra.cfgManager))
	a.registerWorker("插件管理任务", a.clients.pluginManager.Close)
	// pi-agent 与 skills 管理 API（实例持有各自的互斥锁与存储）
	a.clients.piAgentAPI, err = clients.NewPiAgentAPI()
	if err != nil {
		return fmt.Errorf("初始化 pi-agent 管理 API 失败: %w", err)
	}
	a.clients.piRoamAPI, err = clients.NewPiRoamAPI()
	if err != nil {
		return fmt.Errorf("初始化 Pi Roam 管理 API 失败: %w", err)
	}
	skillsDirFn := func() (string, error) {
		return config.ResolveSkillsDir(a.infra.cfgManager.GetSettings().Extensions.SkillsDir)
	}
	a.clients.skillsAPI = clients.NewSkillsAPI(skillsDirFn)
	apiclients.RefreshBuiltin(a.infra.envCfg, a.infra.cfgManager)
	a.registerWorker("技能翻译任务", a.clients.skillsAPI.CloseSkillTranslations)
	a.clients.skillTranslator = newSkillTranslator(gateCaller)

	if report, syncErr := a.clients.skillsAPI.SyncOnStartup(); syncErr != nil {
		slog.Error("[Skills-Sync] 启动同步项目 Skills 到 Agent 失败", "error", syncErr)
	} else if report.Synced > 0 || report.Removed > 0 || len(report.Errors) > 0 {
		logInitf(a.infra.envCfg, "[Skills-Sync] 启动同步完成: synced=%d removed=%d skipped=%d errors=%d", report.Synced, report.Removed, report.Skipped, len(report.Errors))
	}

	return nil
}

func (a *app) initDisguiseSync() {
	a.clients.disguiseSyncer = clients.StartDisguiseAutoSync(a.infra.cfgManager)
	a.registerWorker("伪装版本自动同步", func() error {
		a.clients.disguiseSyncer.Stop()
		return nil
	})
}
