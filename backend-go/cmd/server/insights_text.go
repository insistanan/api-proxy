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
		if err := request.Routing.Validate(caller.CfgManager); err != nil {
			return result, err
		}
		if request.Routing.Model != "" {
			request.Model = request.Routing.Model
		}
		if request.Routing.Protocol != "" {
			request.Kind = request.Routing.Protocol
		}
		global := caller.CfgManager.GetGlobalAISettings()
		canUseGlobal := global.Enabled && (request.APIType == "insights_review" || request.APIType == "insights_profile") &&
			request.Routing.ChannelID == "" && request.Routing.PoolID == "" && request.Routing.Model == "" && request.Routing.Protocol == ""
		useGlobal := strings.TrimSpace(request.Model) == "" && canUseGlobal
		if useGlobal {
			request.Kind = global.Protocol
		}
		if useGlobal && request.Model == "" {
			request.Model = global.Model
		}
		if strings.TrimSpace(request.Model) == "" && !useGlobal {
			return result, fmt.Errorf("尚无可用于此任务的模型，请指定模型")
		}
		kind, err := store.TextKind(ctx, request, caller.CfgManager.GetInsightsSettings().FallbackProtocol, time.Now())
		if err != nil {
			if !canUseGlobal || !errors.Is(err, insights.ErrTextProtocolUnavailable) {
				return result, err
			}
			useGlobal, kind = true, global.Protocol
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
		if useGlobal {
			prompt.ModelMode = llmgate.ModelMapped
		}
		if config.IsFreeModel(request.Model) {
			prompt.ModelMode = llmgate.ModelChannelDefault
			if request.Routing.Model != "" || request.Routing.ChannelID != "" {
				prompt.ModelMode = llmgate.ModelMapped
			}
		}
		if !useGlobal {
			if err := caller.CfgManager.ValidateFreeRequest(kind, request.Model, nil); err != nil {
				return result, err
			}
		}
		var output *llmgate.CallResult
		if useGlobal {
			output, err = textCaller.CallGlobal(ctx, global, prompt)
		} else {
			output, err = textCaller.Call(ctx, request.Routing.ChannelID, prompt)
			if err != nil && canUseGlobal && llmgate.IsModelUnavailable(err) && ctx.Err() == nil && !upstreamcontrol.IsLocalError(err) {
				output, err = textCaller.CallGlobal(ctx, global, prompt)
			}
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
			global := manager.GetGlobalAISettings()
			if global.Enabled {
				return insights.ModelSelection{}, nil
			}
			return insights.ModelSelection{}, fmt.Errorf("暂无有效可用率样本，请在设置中指定用户画像模型")
		}
		return insights.ModelSelection{Model: ranked[0].Model, Kind: ranked[0].kind}, nil
	}
}

func newGlobalAIModelRanker(logs *logger.Store, manager *config.ConfigManager, channelScheduler *scheduler.ChannelScheduler) func(context.Context, string) ([]llmgate.RankedModel, error) {
	return func(ctx context.Context, protocol string) ([]llmgate.RankedModel, error) {
		options, err := (&llmgate.Caller{CfgManager: manager, ChannelScheduler: channelScheduler}).TextChannelOptions(ctx)
		if err != nil {
			return nil, err
		}
		available := make(map[string]bool)
		for _, option := range options {
			if option.Kind == protocol {
				available[option.ID] = true
			}
		}
		upstreams, _, err := manager.GetChannelConfig(protocol)
		if err != nil {
			return nil, err
		}
		aggregates, err := logs.QueryAvailability(ctx, protocol, time.Now())
		if err != nil {
			return nil, err
		}
		rows := availability.RankRows(upstreams, availability.BuildRows(upstreams, aggregates, manager.UpstreamCooldowns(), time.Now()))
		ranked := make([]llmgate.RankedModel, 0, len(rows))
		for _, row := range rows {
			if !available[row.ChannelID] || row.Counts.Success == 0 {
				continue
			}
			ranked = append(ranked, llmgate.RankedModel{ChannelID: row.ChannelID, Model: row.Model})
		}
		return ranked, nil
	}
}
