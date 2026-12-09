package main

import (
	"context"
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
		if err := request.Routing.Validate(caller.CfgManager); err != nil {
			return result, err
		}
		if request.Routing.Model != "" {
			request.Model = request.Routing.Model
		}
		if request.Routing.Protocol != "" {
			request.Kind = request.Routing.Protocol
		}
		if strings.TrimSpace(request.Model) == "" {
			return result, fmt.Errorf("尚无可用于此任务的模型，请指定模型")
		}
		kind, err := store.TextKind(ctx, request, caller.CfgManager.GetInsightsSettings().FallbackProtocol, time.Now())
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
			Model: request.Model, System: request.System, MaxTokens: request.MaxTokens, ModelMode: llmgate.ModelResolved, ChannelKind: scheduler.ChannelKind(kind), ReasoningEffort: effort, Stream: true,
			PoolID:             request.Routing.PoolID,
			AllowUnlistedModel: request.Routing.ChannelID != "",
			Messages:           []llmgate.PromptMessage{{Role: "user", Content: request.Input}},
			Metadata:           llmgate.CallMetadata{APIType: request.APIType, ConversationID: request.SessionKey},
		}
		if config.IsFreeModel(request.Model) {
			prompt.ModelMode = llmgate.ModelChannelDefault
			if request.Routing.Model != "" || request.Routing.ChannelID != "" {
				prompt.ModelMode = llmgate.ModelMapped
			}
		}
		if err := caller.CfgManager.ValidateFreeRequest(kind, request.Model, nil); err != nil {
			return result, err
		}
		output, err := textCaller.Call(ctx, request.Routing.ChannelID, prompt)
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
	return func(ctx context.Context) (insights.ModelSelection, error) {
		type candidate struct {
			availability.Row
			kind string
		}
		ranked := []candidate{}
		now := time.Now()
		for _, kind := range []string{"messages", "responses", "gemini", "chat"} {
			upstreams, _, err := manager.GetChannelConfig(kind)
			if err != nil {
				return insights.ModelSelection{}, err
			}
			aggregates, err := logs.QueryAvailability(ctx, kind, now)
			if err != nil {
				return insights.ModelSelection{}, err
			}
			for _, row := range availability.RankRows(upstreams, availability.BuildRows(upstreams, aggregates, manager.UpstreamCooldowns(), now)) {
				ranked = append(ranked, candidate{Row: row, kind: kind})
			}
		}
		sort.SliceStable(ranked, func(i, j int) bool { return availability.Better(ranked[i].Row, ranked[j].Row) })
		if len(ranked) == 0 {
			return insights.ModelSelection{}, fmt.Errorf("暂无有效可用率样本，请在设置中指定用户画像模型")
		}
		return insights.ModelSelection{Model: ranked[0].Model, Kind: ranked[0].kind}, nil
	}
}
