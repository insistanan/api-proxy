package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	adminai "insistanan/api-proxy/internal/api/admin/ai"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/history"
	"insistanan/api-proxy/internal/clients/mcpsync"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/management/agentflow"
	"insistanan/api-proxy/internal/management/forest"
	"insistanan/api-proxy/internal/management/localembed"
	"insistanan/api-proxy/internal/management/memo"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"insistanan/api-proxy/internal/management/modelfingerprint"
	"insistanan/api-proxy/internal/management/modelsuggestions"
	"insistanan/api-proxy/internal/management/promptlibrary"
	"insistanan/api-proxy/internal/orchestration/cachekeepalive"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/safety/sensitive"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
	"insistanan/api-proxy/internal/storage/usageledger"
)

// app 聚合一次进程运行的全部组件。
// 资源创建后立即登记；停机先停止后台生产者，再逆序释放存储。
type app struct {
	infra      appInfra
	proxy      appProxy
	storage    appStorage
	safety     appSafety
	clients    appClients
	management appManagement
	insights   appInsights
	lifecycle  appLifecycle
}

type appInfra struct {
	envCfg     *config.EnvConfig
	cfgManager *config.ConfigManager
	engine     http.Handler
}

type appProxy struct {
	sessionManager       *session.SessionManager
	geminiShadows        *providers.GeminiShadowStore
	reasoningCache       *providers.ReasoningCache
	conversationRegistry *conversation.Registry
	channelScheduler     *scheduler.ChannelScheduler
	cacheKeepalive       *cachekeepalive.Manager
}

type appStorage struct {
	logStore        *logger.Store
	requestLogStore *metrics.RequestLogStore
	usageLedger     *usageledger.Store
	metricsStore    *metrics.SQLiteStore
	metricsByKind   map[scheduler.ChannelKind]*metrics.MetricsManager
	profileManager  *metrics.ProfileManager
}

type appSafety struct {
	blockedStore          *sensitive.BlockedStore
	allowlistStore        *sensitive.AllowlistStore
	gateStore             *sensitive.GateStore
	mappingStore          *sensitive.MappingStore
	cmdGate               *pipeline.CmdGate
	contentSafetyPipeline *pipeline.Pipeline
	aiCaller              *llmgate.Caller
}

type appClients struct {
	localHistory    *history.Service
	pluginManager   *clients.PluginManager
	mcpService      *mcpsync.Service
	piAgentAPI      *clients.PiAgentAPI
	piRoamAPI       *clients.PiRoamAPI
	skillsAPI       *clients.SkillsAPI
	skillTranslator clients.SkillTranslator
	disguiseSyncer  *clients.DisguiseSyncer
}

type appManagement struct {
	library             *adminai.Service
	localModels         *localembed.Manager
	forest              *forest.Store
	modelSuggestions    *modelsuggestions.Store
	modelTests          *modelcatalog.TestStore
	quickTests          *modelcatalog.QuickTestJobs
	fingerprintService  *modelfingerprint.Service
	fingerprintJobs     *modelfingerprint.Jobs
	fingerprintSchedule *fingerprintScheduleWorker
	promptLibrary       *promptlibrary.Store
	agentFlowStore      *agentflow.Store
	agentDrivers        map[string]func(context.Context) (agentflow.AgentDriver, error)
	memoStore           *memo.Store
}

type appInsights struct {
	insightsStore     *insights.Store
	insightsExtractor *insights.Extractor
	insightsService   *insights.Service
}

type appLifecycle struct {
	cleanups     []appCleanup
	workers      []appCleanup
	shutdownOnce sync.Once
	shutdownErr  error
	startupMem   []startupMemSample
}

// newApp 构造并装配全部组件：基础设施 → 存储 → 调度器 → 路由。
// 只做装配，不启动监听；进程退出统一走 shutdown。
// 初始化中途失败也遵循生产者先于存储退出的依赖顺序。
func newApp(ctx context.Context) (_ *app, err error) {
	a := &app{}
	a.registerCleanup("上游 HTTP 连接池", func() error {
		httpclient.GetManager().CloseIdleConnections()
		return nil
	})
	defer func() {
		if err != nil {
			err = errors.Join(err, a.shutdown())
		}
	}()

	if err := a.initTimed("配置与日志", a.initConfigAndLogs); err != nil {
		return nil, err
	}
	//nolint:errcheck // 三个阶段均无错误返回，只借用 initTimed 的阶段内存采样
	_ = a.initTimed("用量账本", func() error { a.initUsageJournal(); return nil })
	//nolint:errcheck // 同上
	_ = a.initTimed("模型建议", func() error { a.initModelSuggestions(); return nil })
	//nolint:errcheck // 同上
	_ = a.initTimed("提示词库", func() error { a.initPromptLibrary(".config/prompt-library.db"); return nil })
	//nolint:errcheck // 智能体编排初始化失败仅禁用该页面。
	_ = a.initTimed("智能体编排", func() error { a.initAgentFlow(); return nil })
	//nolint:errcheck // 备忘录初始化失败仅禁用管理功能。
	_ = a.initTimed("备忘录", func() error { a.initMemo(); return nil })
	if err := a.initTimed("洞察存储", func() error {
		return a.initInsightsStore(context.Background(), ".config/insights.db")
	}); err != nil {
		return nil, err
	}
	if err := a.initTimed("业务存储", a.initStores); err != nil {
		return nil, err
	}
	if err := a.initTimed("调度与画像", a.initScheduling); err != nil {
		return nil, err
	}
	gateCaller := &llmgate.Caller{
		EnvConfig:        a.infra.envCfg,
		CfgManager:       a.infra.cfgManager,
		ChannelScheduler: a.proxy.channelScheduler,
		RequestLogStore:  a.storage.requestLogStore,
	}
	gateCaller.RankModels = newGlobalAIModelRanker(a.storage.logStore, a.infra.cfgManager, a.proxy.channelScheduler)
	a.safety.aiCaller = gateCaller
	if err := a.initTimed("内容安全", func() error { return a.initSafety(gateCaller) }); err != nil {
		return nil, err
	}
	a.proxy.cacheKeepalive = cachekeepalive.New(a.infra.cfgManager, proxycore.CheckCacheKeepalivePrompt(a.safety.contentSafetyPipeline), func(fact tokenusage.Fact) {
		if a.storage.usageLedger != nil {
			a.storage.usageLedger.Record(fact)
		}
	})
	a.registerWorker("缓存保活", func() error { a.proxy.cacheKeepalive.Stop(); return nil })
	if err := a.initTimed("客户端与拓展", func() error { return a.initClients(gateCaller) }); err != nil {
		return nil, err
	}
	if err := a.initLibrary(); err != nil {
		return nil, fmt.Errorf("初始化搜索失败：%w", err)
	}
	a.initDisguiseSync()
	if err := a.initTimed("素材抽取", a.startInsightsExtractor); err != nil {
		return nil, err
	}
	if err := a.initTimed("会话分析", func() error { return a.initInsightsService(gateCaller) }); err != nil {
		return nil, err
	}
	if a.management.agentFlowStore != nil {
		if err := a.startAgentFlow(ctx); err != nil {
			slog.Error("[AgentFlow] 无法独占本机编排通道，已禁用智能体编排", "error", err)
			a.management.agentFlowStore = nil
			a.management.agentDrivers = nil
		}
	}
	a.infra.engine = a.setupHTTP()
	a.insights.insightsService.Start()
	a.startFingerprintSchedule()
	a.logStartupMemSummary()

	return a, nil
}
