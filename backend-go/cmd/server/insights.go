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
	a.insightsStore = store
	a.registerCleanup("对话素材存储", store.Close)
	return nil
}

func (a *app) initInsightsService(caller *llmgate.Caller) error {
	service, err := insights.NewService(a.insightsStore, newInsightsTextCaller(a.insightsStore, caller), a.insightsImageCaller, newInsightsModelSelector(a.logStore, a.cfgManager), a.cfgManager.GetInsightsSettings, sensitive.RedactAuditText)
	if err != nil {
		return fmt.Errorf("初始化对话复盘与群聊失败: %w", err)
	}
	service.SetScheduleSettings(a.cfgManager.GetScheduleSettings)
	a.insightsService = service
	a.registerWorker("对话复盘与群聊", service.Close)
	return nil
}

func (a *app) startInsightsExtractor() error {
	extractor, err := insights.StartExtractor(a.insightsStore, insightsLogSource{logs: a.logStore, history: a.localHistory}, func() bool {
		return a.cfgManager.GetGatewaySettings().EnableRequestLogs
	}, a.cfgManager.GetScheduleSettings)
	if err != nil {
		return fmt.Errorf("启动对话素材抽取器失败: %w", err)
	}
	a.insightsExtractor = extractor
	a.registerWorker("对话素材抽取器", extractor.Close)
	return nil
}
