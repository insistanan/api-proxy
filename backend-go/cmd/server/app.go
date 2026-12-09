package main

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	adminextensions "insistanan/api-proxy/internal/api/admin/extensions"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/history"
	"insistanan/api-proxy/internal/clients/mcpsync"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/management/forest"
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
	"sync"
)

// app 聚合一次进程运行的全部组件。
// 资源创建后立即登记；停机先停止后台生产者，再逆序释放存储。
type app struct {
	envCfg                *config.EnvConfig
	cfgManager            *config.ConfigManager
	logStore              *logger.Store
	requestLogStore       *metrics.RequestLogStore
	usageLedger           *usageledger.Store
	forest                *forest.Store
	modelSuggestions      *modelsuggestions.Store
	promptLibrary         *promptlibrary.Store
	insightsStore         *insights.Store
	insightsExtractor     *insights.Extractor
	insightsService       *insights.Service
	blockedStore          *sensitive.BlockedStore
	gateStore             *sensitive.GateStore
	mappingStore          *sensitive.MappingStore
	cmdGate               *pipeline.CmdGate
	contentSafetyPipeline *pipeline.Pipeline
	sessionManager        *session.SessionManager
	geminiShadows         *providers.GeminiShadowStore
	conversationRegistry  *conversation.Registry
	metricsStore          *metrics.SQLiteStore
	metricsByKind         map[scheduler.ChannelKind]*metrics.MetricsManager
	channelScheduler      *scheduler.ChannelScheduler
	cacheKeepalive        *cachekeepalive.Manager
	profileManager        *metrics.ProfileManager
	localHistory          *history.Service
	pluginManager         *clients.PluginManager
	mcpService            *mcpsync.Service
	piAgentAPI            *clients.PiAgentAPI
	skillsAPI             *clients.SkillsAPI
	skillTranslator       clients.SkillTranslator
	extensionsGitAPI      *adminextensions.ExtensionsGitAPI
	disguiseSyncer        *clients.DisguiseSyncer
	engine                *gin.Engine
	cleanups              []appCleanup
	workers               []appCleanup
	shutdownOnce          sync.Once
	shutdownErr           error
}

// newApp 构造并装配全部组件：基础设施 → 存储 → 调度器 → 路由。
// 只做装配，不启动监听；进程退出统一走 shutdown。
// 初始化中途失败也遵循生产者先于存储退出的依赖顺序。
func newApp() (_ *app, err error) {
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

	if err := a.initConfigAndLogs(); err != nil {
		return nil, err
	}
	a.initUsageJournal()
	a.initModelSuggestions()
	a.initPromptLibrary(".config/prompt-library.db")
	if err := a.initInsightsStore(context.Background(), ".config/insights.db"); err != nil {
		return nil, err
	}
	if err := a.initStores(); err != nil {
		return nil, err
	}
	if err := a.initScheduling(); err != nil {
		return nil, err
	}
	gateCaller := &llmgate.Caller{
		EnvConfig:        a.envCfg,
		CfgManager:       a.cfgManager,
		ChannelScheduler: a.channelScheduler,
		RequestLogStore:  a.requestLogStore,
	}
	if err := a.initSafety(gateCaller); err != nil {
		return nil, err
	}
	a.cacheKeepalive = cachekeepalive.New(a.cfgManager, proxycore.CheckCacheKeepalivePrompt(a.contentSafetyPipeline), func(fact tokenusage.Fact) {
		if a.usageLedger != nil {
			a.usageLedger.Record(fact)
		}
	})
	a.registerWorker("缓存保活", func() error { a.cacheKeepalive.Stop(); return nil })
	if err := a.initClients(gateCaller); err != nil {
		return nil, err
	}
	a.initDisguiseSync()
	if err := a.startInsightsExtractor(); err != nil {
		return nil, err
	}
	if err := a.initInsightsService(gateCaller); err != nil {
		return nil, err
	}
	a.engine = a.setupHTTP()
	a.insightsService.Start()

	return a, nil
}
