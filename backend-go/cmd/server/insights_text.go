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
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/storage/logger"
)

func newInsightsTextCaller(store *insights.Store, caller *llmgate.Caller) insights.TextCaller {
	slots := make(chan struct{}, 1)
	return func(ctx context.Context, request insights.TextRequest) (insights.TextResult, error) {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return insights.TextResult{}, ctx.Err()
		}
		defer func() { <-slots }()
		ctx = upstreamcontrol.WithBackgroundAdmission(ctx)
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
		effort := request.ReasoningEffort
		if effort == "" {
			effort = "high"
		}
		prompt := llmgate.Prompt{
			Model: request.Model, System: request.System, MaxTokens: request.MaxTokens, OverrideModel: true, ResolvedModel: true, SingleChannel: true, ReasoningEffort: effort, Stream: true,
			Messages: []llmgate.PromptMessage{{Role: "user", Content: request.Input}},
			Metadata: llmgate.CallMetadata{APIType: request.APIType, ConversationID: request.SessionKey},
		}
		var output *llmgate.CallResult
		if route.ChannelID != "" {
			prompt.ResolvedModel = true
			prompt.ChannelKind = scheduler.ChannelKind(route.Kind)
			output, err = textCaller.Call(ctx, route.ChannelID, prompt)
			if err != nil && ctx.Err() == nil && !errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
				firstErr := err
				prompt.ExcludedChannels = []llmgate.ChannelRef{{Kind: prompt.ChannelKind, ID: route.ChannelID}}
				prompt.ChannelKind = ""
				// 只换渠道，保持成员/会话的实际模型，禁止历史别名被重新映射到其他家族。
				output, err = textCaller.Call(ctx, "", prompt)
				if err != nil {
					if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
						// 历史渠道已有真实发送，不能按完全未发送的暂缓任务退还额度。
						err = fmt.Errorf("历史渠道失败: %w；备用渠道暂忙: %v", firstErr, err)
					} else {
						err = fmt.Errorf("历史渠道和重新编排均失败: %w", errors.Join(firstErr, err))
					}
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
			return "", fmt.Errorf("暂无有效可用率样本，请在设置中指定用户画像模型")
		}
		return ranked[0].Model, nil
	}
}
