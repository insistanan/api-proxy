package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"time"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/applog"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"insistanan/api-proxy/internal/orchestration/circuit"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/safety/sensitive"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func (a *app) initConfigAndLogs() error {
	var err error
	// 初始化配置管理器
	a.infra.envCfg, err = config.LoadEnvConfig()
	if err != nil {
		return fmt.Errorf("加载启动配置失败: %w", err)
	}

	// 先加载并迁移设置，日志路径和指标保留期必须在存储初始化前确定。
	a.infra.cfgManager, err = config.NewConfigManager(".config/config.json")
	if err != nil {
		return fmt.Errorf("初始化配置管理器失败: %w", err)
	}
	a.registerWorker("配置管理器", a.infra.cfgManager.Close)
	a.infra.envCfg = a.infra.envCfg.WithSettings(a.infra.cfgManager)
	if err := a.infra.cfgManager.EnsureFreeChannels(); err != nil {
		return fmt.Errorf("初始化免费分组失败: %w", err)
	}

	// 日志存储关闭后，仍有基础设施的清理事件要输出。
	previous, output, flags := slog.Default(), log.Writer(), log.Flags()
	a.storage.logStore, err = logger.Setup(logger.Config{
		DBPath: logger.DefaultDBPath,
		PolicyProvider: func() logger.StoragePolicy {
			settings := a.infra.cfgManager.GetGatewaySettings()
			return logger.StoragePolicy{RuntimeDays: settings.LogRetentionDays, CallDays: settings.LogRetentionDays, BodyDays: settings.LogRetentionDays, BudgetMB: settings.LogBudgetMB}
		},
		CleanupInterval: func() time.Duration {
			return time.Duration(a.infra.cfgManager.GetScheduleSettings().LogCleanupMinutes) * time.Minute
		},
	})
	if err != nil {
		return fmt.Errorf("初始化日志系统失败: %w", err)
	}
	a.registerCleanup("日志存储", func() error {
		slog.SetDefault(previous)
		log.SetOutput(output)
		log.SetFlags(flags)
		return a.storage.logStore.Close()
	})
	env := a.infra.envCfg
	if err := applog.Configure(env.LogLevel, env.LogFormat, env.LogToConsole, a.storage.logStore.RecordRuntimeLog); err != nil {
		return err
	}
	slog.Info("[Logger-Init] 日志系统已初始化")
	a.storage.requestLogStore = metrics.NewRequestLogStore(a.storage.logStore)
	return nil
}

func (a *app) initStores() error {
	var err error
	a.management.modelTests, err = modelcatalog.OpenTestStore(context.Background(), ".config/model-tests.db")
	if err != nil {
		return fmt.Errorf("初始化快捷测试记录失败: %w", err)
	}
	a.registerCleanup("快捷测试记录", a.management.modelTests.Close)
	a.management.quickTests, err = modelcatalog.NewQuickTestJobs(a.management.modelTests, a.runQuickTest)
	if err != nil {
		return fmt.Errorf("初始化后台快捷测试失败: %w", err)
	}
	a.registerWorker("后台快捷测试", a.management.quickTests.Close)

	blockedDB, err := sqlitedb.Open(".config/blocked-logs.db")
	if err != nil {
		return err
	}
	a.registerCleanup("内容安全数据库", blockedDB.Close)
	a.safety.blockedStore, err = sensitive.NewBlockedStoreWithDB(blockedDB)
	if err != nil {
		return fmt.Errorf("初始化内容安全拦截记录存储失败: %w", err)
	}
	a.registerCleanup("拦截记录存储", a.safety.blockedStore.Close)
	a.safety.allowlistStore, err = sensitive.NewAllowlistStoreWithDB(blockedDB)
	if err != nil {
		return fmt.Errorf("初始化内容安全放行列表存储失败: %w", err)
	}
	a.registerCleanup("放行列表存储", a.safety.allowlistStore.Close)
	a.infra.cfgManager.SetAllowlistStore(a.safety.allowlistStore)
	if err := a.infra.cfgManager.SyncAllowlistEntries(); err != nil {
		return fmt.Errorf("同步内容安全放行列表到 SQLite 失败: %w", err)
	}
	logInitf(a.infra.envCfg, "[ContentSafety-Init] 拦截记录与放行列表存储已初始化")

	// 初始化会话管理器（Responses API 专用），与对话记录共用持久化数据库。
	conversationDB, err := sqlitedb.Open(".config/conversations.db")
	if err != nil {
		return err
	}
	a.registerCleanup("对话数据库", conversationDB.Close)
	a.proxy.sessionManager, err = session.NewPersistentSessionManagerWithDB(
		conversationDB,
		7*24*time.Hour, // 与对话记录一致，保留 7 天
		0,              // 不按消息数删除整段会话
		0,              // 不按 Token 数删除整段会话
		func() time.Duration {
			return time.Duration(a.infra.cfgManager.GetScheduleSettings().SessionCleanupMinutes) * time.Minute
		},
	)
	if err != nil {
		return fmt.Errorf("初始化 Responses 会话持久化存储失败: %w", err)
	}
	a.registerWorker("Responses 会话", func() error { a.proxy.sessionManager.Stop(); return nil })
	a.proxy.sessionManager.SetMaxSessions(5000) // 全局最多 5000 个活跃 session
	// 内存历史缓存预算跟随持久化设置实时变化；0 表示不缓存，历史仅落库。
	a.proxy.sessionManager.SetHistoryBudgetProvider(func() int {
		mb := a.infra.cfgManager.GetGatewaySettings().HistoryCacheMB
		if mb <= 0 {
			return 0
		}
		return mb << 20
	})
	logInitf(a.infra.envCfg, "[Session-Init] 持久化会话管理器已初始化 (保留: 7天, 上限: 5000)")

	// 对话存储先于调度组件创建，关闭时必须等依赖它的生产者退出。
	a.proxy.conversationRegistry, err = conversation.NewPersistentRegistryWithDB(conversationDB,
		func() time.Duration {
			return time.Duration(a.infra.cfgManager.GetScheduleSettings().ConversationCleanupMinutes) * time.Minute
		},
	)
	if err != nil {
		return fmt.Errorf("初始化对话持久化存储失败: %w", err)
	}
	a.registerWorker("对话注册表", a.proxy.conversationRegistry.Stop)
	if err := a.proxy.sessionManager.BindRegistry(a.proxy.conversationRegistry); err != nil {
		return fmt.Errorf("绑定会话生命周期失败: %w", err)
	}
	a.proxy.geminiShadows = providers.NewGeminiShadowStore(a.proxy.sessionManager)
	a.registerCleanup("Gemini 签名缓存", a.proxy.geminiShadows.Close)
	a.proxy.reasoningCache = providers.NewReasoningCache()
	a.registerCleanup("推理内容缓存", a.proxy.reasoningCache.Close)
	a.proxy.conversationRegistry.RegisterCacheInvalidator("protocol", func(id string) {
		if id == "" {
			session.DefaultResponseChainManager().ClearAll()
		} else {
			session.DefaultResponseChainManager().Clear(id)
		}
		a.proxy.geminiShadows.ClearConversation(id)
		a.proxy.reasoningCache.ClearConversation(id)
	})

	// 初始化指标持久化存储；历史 API Key 与指标同库。
	a.storage.metricsStore, err = metrics.NewSQLiteStore(&metrics.SQLiteStoreConfig{
		DBPath:        ".config/metrics.db",
		RetentionDays: a.infra.envCfg.MetricsRetentionDays,
		RetentionDaysProvider: func() int {
			return a.infra.cfgManager.GetGatewaySettings().MetricsRetentionDays
		},
		CleanupInterval: func() time.Duration {
			return time.Duration(a.infra.cfgManager.GetScheduleSettings().MetricsCleanupHours) * time.Hour
		},
	})
	if err != nil {
		return fmt.Errorf("初始化指标持久化存储失败: %w", err)
	}
	a.registerCleanup("指标存储", a.storage.metricsStore.Close)

	// 历史 API Key 属运行时数据，跟随指标库保存。
	a.infra.cfgManager.SetHistoricalKeyStore(a.storage.metricsStore)
	if err := a.infra.cfgManager.SyncHistoricalKeys(); err != nil {
		return fmt.Errorf("同步历史 API Key 到指标库失败: %w", err)
	}

	// 危险命令 AI 闸门：存储与拦截记录同库；遗留的 waiting 记录一律按拦截处理
	// （重启后内存等待者已不存在）。
	a.safety.gateStore, err = sensitive.NewGateStoreWithDB(blockedDB)
	if err != nil {
		return fmt.Errorf("初始化危险命令 AI 闸门存储失败: %w", err)
	}
	a.registerCleanup("命令闸门存储", a.safety.gateStore.Close)
	if expired, expireErr := a.safety.gateStore.ExpireStalePending(context.Background()); expireErr != nil {
		return fmt.Errorf("清理重启前命令确认记录失败: %w", expireErr)
	} else if expired > 0 {
		slog.Info("[审核-初始化] 已将重启前遗留的待确认记录标记为过期（按拦截处理）", "expired", expired)
	}
	return nil
}

func (a *app) initScheduling() error {
	// 每类协议入口分别使用独立的指标管理器，共用渠道调度器，
	// 各管理器共用同一份指标存储，并按入口类型区分记录。
	metricsKinds := scheduler.ChannelKinds()
	a.storage.metricsByKind = make(map[scheduler.ChannelKind]*metrics.MetricsManager, len(metricsKinds))
	for _, kind := range metricsKinds {
		// apiType 必须无条件传入：空串会被当成 messages 口径，
		// 影响 Token 统计的缓存口径归属。
		manager := metrics.NewMetricsManagerWithPersistence(
			a.infra.envCfg.MetricsWindowSize, a.infra.envCfg.MetricsFailureThreshold, a.storage.metricsStore, string(kind),
			func() time.Duration {
				return time.Duration(a.infra.cfgManager.GetScheduleSettings().MetricsCleanupHours) * time.Hour
			},
		)
		// Key 级滑动窗口熔断同样受管理台“熔断机制”开关控制，按入口协议读取。
		protocol := string(kind)
		manager.SetCircuitEnabledProvider(func() bool {
			return a.infra.cfgManager.GetCircuitBreakerEnabledForProtocol(protocol)
		})
		a.storage.metricsByKind[kind] = manager
	}

	traceAffinityManager := session.NewTraceAffinityManager()

	// 初始化 URL 管理器（非阻塞，动态排序）
	urlManager := urlhealth.NewURLManager(30*time.Second, 3) // 30秒冷却期，连续3次失败后移到末尾
	logInitf(a.infra.envCfg, "[URLManager-Init] URL管理器已初始化 (冷却期: 30秒, 最大连续失败: 3)")

	a.proxy.channelScheduler = scheduler.NewChannelScheduler(
		a.infra.cfgManager,
		a.storage.metricsByKind,
		traceAffinityManager,
		urlManager,
	)
	a.registerWorker("调度与观测", func() error { a.proxy.channelScheduler.Stop(); return nil })
	a.proxy.channelScheduler.SetConversationRegistry(a.proxy.conversationRegistry)
	logInitf(a.infra.envCfg, "[Scheduler-Init] 多渠道调度器已初始化 (失败率阈值: %.0f%%, 滑动窗口: %d)",
		a.storage.metricsByKind[scheduler.ChannelKindMessages].GetFailureThreshold()*100,
		a.storage.metricsByKind[scheduler.ChannelKindMessages].GetWindowSize())

	// 渠道级三态熔断器以 circuit.DefaultConfig() 为唯一默认来源，不从旧 CIRCUIT_* 环境变量读取。
	// 是否启用按入口协议读取管理台开关，关闭后不再依据健康度剔除渠道。
	circuitConfig := circuit.DefaultConfig()
	circuitManager := circuit.NewManager(circuitConfig, true)
	circuitManager.SetEnabledProvider(a.infra.cfgManager.GetCircuitBreakerEnabledForProtocol)
	a.proxy.channelScheduler.SetCircuitManager(circuitManager)
	logInitf(a.infra.envCfg, "[Circuit-Init] 渠道级熔断已注册 (连续失败阈值: %d, 错误率: %.0f%%, 最小样本: %d, 冷却: %ds, 半开成功阈值: %d)",
		circuitConfig.FailureThreshold, circuitConfig.ErrorRateThreshold*100, circuitConfig.MinRequests,
		int(circuitConfig.Cooldown/time.Second), circuitConfig.SuccessThreshold)

	// 性能画像与渠道性能报告（/api/performance/report）：仅用于观测展示，
	// 不参与生产选渠——默认遵循配置顺序，健康促销在分组内临时优先。
	a.storage.profileManager = metrics.NewProfileManager(
		func() time.Duration {
			return time.Duration(a.infra.cfgManager.GetScheduleSettings().PerformanceScoreSeconds) * time.Second
		},
	)
	a.proxy.channelScheduler.SetProfileManager(a.storage.profileManager)
	if err := a.proxy.channelScheduler.InitializeProfiles(); err != nil {
		return err
	}
	logInitf(a.infra.envCfg, "[Main] 渠道性能画像已启用（仅观测展示，默认按配置顺序选渠，健康促销在分组内临时优先）")
	return nil
}

func (a *app) initSafety(gateCaller *llmgate.Caller) error {
	a.safety.cmdGate = pipeline.NewCmdGate(a.infra.cfgManager, gateCaller, a.safety.gateStore, a.safety.blockedStore)
	a.registerWorker("命令审核任务", a.safety.cmdGate.Close)
	// 持久映射库在启动时初始化，是否使用由每次请求的配置快照决定。
	// 只有 mask 模式会向请求注入映射库：占位符密钥从主密钥派生，
	// 映射以 AES-256-GCM 加密保存。block 模式不写入脱敏映射，拦截记录仍正常保存。
	var err error
	a.safety.mappingStore, err = sensitive.NewMappingStore(".config/redaction-mappings.db", ".config/master-key",
		func() time.Duration {
			return time.Duration(a.infra.cfgManager.GetScheduleSettings().SensitiveMappingCleanupHours) * time.Hour
		},
	)
	if err != nil {
		return fmt.Errorf("初始化可逆脱敏持久映射库失败: %w", err)
	}
	a.registerCleanup("持久映射存储", a.safety.mappingStore.Close)
	a.safety.contentSafetyPipeline = pipeline.NewContentSafetyPipelineWithMappingStore(a.infra.cfgManager, a.safety.blockedStore, a.safety.cmdGate, a.safety.mappingStore)
	a.registerWorker("安全历史清理", sensitive.StartHistoryRetention(a.safety.blockedStore, a.safety.gateStore,
		func() time.Duration {
			return time.Duration(a.infra.cfgManager.GetScheduleSettings().SafetyHistoryCleanupMinutes) * time.Minute
		},
	))
	return nil
}
