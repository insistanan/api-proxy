package main

import (
	"context"
	"fmt"
	adminextensions "insistanan/api-proxy/internal/api/admin/extensions"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/history"
	"insistanan/api-proxy/internal/clients/plugins"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/forest"
	"insistanan/api-proxy/internal/management/memo"
	"insistanan/api-proxy/internal/management/modelsuggestions"
	"insistanan/api-proxy/internal/management/promptlibrary"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/storage/usageledger"
	"log"
	"path/filepath"
	"time"
)

func (a *app) initUsageJournal() {
	const ledgerPath = ".config/usage-ledger.db"
	ledger, ledgerErr := usageledger.Open(ledgerPath)
	if ledgerErr != nil {
		log.Printf("[UsageLedger-Open] 用量账本不可用: %v", ledgerErr)
		if err := usageledger.MarkUnavailable(ledgerPath, time.Now()); err != nil {
			log.Printf("[UsageLedger-Open] 保存用量停写标记失败: %v", err)
		}
	} else {
		a.usageLedger = ledger
		a.registerCleanup("用量账本", ledger.Close)
		forestStore, forestErr := forest.Open(".config/forest.db", ledger,
			func() time.Duration {
				return time.Duration(a.cfgManager.GetScheduleSettings().ForestSyncSeconds) * time.Second
			},
		)
		if forestErr != nil {
			log.Printf("[Forest-Open] 个人森林不可用: %v", forestErr)
		} else {
			a.forest = forestStore
			a.registerWorker("个人森林", forestStore.Close)
		}
	}
}

func (a *app) initModelSuggestions() {
	modelSuggestions, err := modelsuggestions.Open(context.Background(), ".config/model-suggestions.db")
	if err != nil {
		log.Printf("[ModelSuggestions-Open] 模型建议不可用: %v", err)
		return
	}
	a.modelSuggestions = modelSuggestions
	a.registerCleanup("模型建议存储", modelSuggestions.Close)
}

func (a *app) initPromptLibrary(path string) {
	store, err := promptlibrary.Open(context.Background(), path)
	if err != nil {
		log.Printf("[PromptLibrary-Open] 提示词库不可用: %v", err)
		return
	}
	a.promptLibrary = store
	a.registerCleanup("提示词库", store.Close)
}

func (a *app) initMemo() {
	root, err := config.WorkspaceRoot()
	if err != nil {
		log.Printf("[Memo-Open] 解析备忘录附件目录失败: %v", err)
		return
	}
	store, err := memo.Open(context.Background(), ".config/memo.db", filepath.Join(root, "Memo"))
	if err != nil {
		log.Printf("[Memo-Open] 备忘录不可用: %v", err)
		return
	}
	a.memoStore = store
	a.registerCleanup("备忘录", store.Close)
}

func (a *app) initClients(gateCaller *llmgate.Caller) error {
	var err error
	a.localHistory = history.New()
	a.mcpService = clients.NewMCPService(".config/mcp.json")
	a.pluginManager = clients.NewPluginManager(plugins.New(a.cfgManager))
	a.registerWorker("插件管理任务", a.pluginManager.Close)
	// pi-agent 与 skills 管理 API（实例持有各自的互斥锁与存储）
	a.piAgentAPI, err = clients.NewPiAgentAPI()
	if err != nil {
		return fmt.Errorf("初始化 pi-agent 管理 API 失败: %w", err)
	}
	skillsDirFn := func() (string, error) {
		return config.ResolveSkillsDir(a.cfgManager.GetSettings().Extensions.SkillsDir)
	}
	a.skillsAPI = clients.NewSkillsAPI(skillsDirFn)
	a.registerWorker("技能翻译任务", a.skillsAPI.CloseSkillTranslations)
	a.skillTranslator = newSkillTranslator(gateCaller)

	if report, syncErr := a.skillsAPI.SyncOnStartup(); syncErr != nil {
		log.Printf("[Skills-Sync] 启动同步项目 Skills 到 Agent 失败: %v", syncErr)
	} else if report.Synced > 0 || report.Removed > 0 || len(report.Errors) > 0 {
		logInitf(a.envCfg, "[Skills-Sync] 启动同步完成: synced=%d removed=%d skipped=%d errors=%d", report.Synced, report.Removed, report.Skipped, len(report.Errors))
	}
	a.registerWorker("Skills 定期补齐与收集", a.skillsAPI.StartMaintenance(a.cfgManager.GetScheduleSettings))
	a.extensionsGitAPI = adminextensions.NewExtensionsGitAPI(a.cfgManager, a.skillsAPI)
	return nil
}

func (a *app) initDisguiseSync() {
	a.disguiseSyncer = clients.StartDisguiseAutoSync(a.cfgManager)
	a.registerWorker("伪装版本自动同步", func() error {
		a.disguiseSyncer.Stop()
		return nil
	})
}
