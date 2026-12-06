package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/storage/logger"
)

func newInsightsTextCaller(store *insights.Store, caller *llmgate.Caller) insights.TextCaller {
	return func(ctx context.Context, request insights.TextRequest) (insights.TextResult, error) {
		var result insights.TextResult
		if strings.TrimSpace(request.Model) == "" {
			return result, fmt.Errorf("尚无可用于此任务的模型，请指定模型")
		}
		route, err := store.HistoricalRoute(ctx, request.Model, time.Now())
		if err != nil {
			return result, err
		}
		textCaller := *caller
		textCaller.TimeoutSecs = request.TimeoutSecs
		prompt := llmgate.Prompt{
			Model: request.Model, System: request.System, MaxTokens: request.MaxTokens, OverrideModel: true, SingleChannel: true,
			Messages: []llmgate.PromptMessage{{Role: "user", Content: request.Input}},
			Metadata: llmgate.CallMetadata{APIType: request.APIType, ConversationID: request.SessionKey},
		}
		var output *llmgate.CallResult
		if route.ChannelID != "" {
			prompt.ResolvedModel = true
			prompt.ChannelKind = scheduler.ChannelKind(route.Kind)
			output, err = textCaller.Call(ctx, route.ChannelID, prompt)
			if err != nil && ctx.Err() == nil {
				firstErr := err
				prompt.ExcludedChannels = []llmgate.ChannelRef{{Kind: prompt.ChannelKind, ID: route.ChannelID}}
				prompt.ChannelKind = ""
				prompt.Model = route.RequestedModel
				prompt.ResolvedModel = false
				output, err = textCaller.Call(ctx, "", prompt)
				if err != nil {
					err = fmt.Errorf("历史渠道和重新编排均失败: %w", errors.Join(firstErr, err))
				}
			}
		} else {
			output, err = textCaller.Call(ctx, "", prompt)
		}
		if err != nil {
			return result, err
		}
		if output.StopReason == "max_tokens" {
			return result, fmt.Errorf("模型达到输出上限，未保存截断结果")
		}
		if strings.TrimSpace(output.Text) == "" {
			return result, fmt.Errorf("模型返回空内容")
		}
		return insights.TextResult{Text: output.Text, Model: output.Model, ChannelName: output.ChannelName}, nil
	}
}

func newInsightsModelSelector(logs *logger.Store, manager *config.ConfigManager) insights.ModelSelector {
	return func(ctx context.Context) (string, error) {
		ranked := []availability.Row{}
		now := time.Now()
		for _, kind := range []string{"messages", "responses", "gemini", "chat"} {
			upstreams, _, err := manager.GetChannelConfig(kind)
			if err != nil {
				return "", err
			}
			aggregates, err := logs.QueryAvailability(ctx, kind, now)
			if err != nil {
				return "", err
			}
			ranked = append(ranked, availability.RankRows(upstreams, availability.BuildRows(upstreams, aggregates, manager.UpstreamCooldowns(), now))...)
		}
		sort.SliceStable(ranked, func(i, j int) bool { return availability.Better(ranked[i], ranked[j]) })
		if len(ranked) == 0 {
			return "", fmt.Errorf("暂无有效可用率样本，请在设置中指定复盘模型")
		}
		return ranked[0].Model, nil
	}
}
