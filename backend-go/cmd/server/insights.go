package main

import (
	"context"
	"fmt"

	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func (a *app) initInsightsStore(ctx context.Context, path string) error {
	store, err := insights.Open(ctx, path)
	if err != nil {
		return fmt.Errorf("初始化对话素材存储失败: %w", err)
	}
	a.insights.insightsStore = store
	a.registerCleanup("对话素材存储", store.Close)
	return nil
}

func (a *app) initInsightsService(caller *llmgate.Caller) error {
	service, err := insights.NewService(a.insights.insightsStore, newInsightsTextCaller(a.insights.insightsStore, caller), a.insightsImageCaller, newInsightsModelSelector(a.storage.logStore, a.infra.cfgManager), a.infra.cfgManager.GetInsightsSettings, sensitive.RedactAuditText)
	if err != nil {
		return fmt.Errorf("初始化对话复盘与群聊失败: %w", err)
	}
	service.SetScheduleSettings(a.infra.cfgManager.GetScheduleSettings)
	a.insights.insightsService = service
	a.registerWorker("对话复盘与群聊", service.Close)
	return nil
}

func (a *app) startInsightsExtractor() error {
	extractor, err := insights.StartExtractor(a.insights.insightsStore, insightsLogSource{logs: a.storage.logStore, history: a.clients.localHistory}, func() bool {
		return a.infra.cfgManager.GetGatewaySettings().EnableRequestLogs
	}, a.infra.cfgManager.GetScheduleSettings)
	if err != nil {
		return fmt.Errorf("启动对话素材抽取器失败: %w", err)
	}
	a.insights.insightsExtractor = extractor
	a.registerWorker("对话素材抽取器", extractor.Close)
	return nil
}
