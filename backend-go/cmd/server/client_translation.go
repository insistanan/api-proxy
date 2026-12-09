package main

import (
	"context"
	"errors"
	"time"

	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/llmgate"
)

// newSkillTranslator 将内部模型调用适配为技能翻译，输出截断时拒绝保存。
func newSkillTranslator(caller *llmgate.Caller) clients.SkillTranslator {
	translationCaller := *caller
	translationCaller.TimeoutSecs = int((10 * time.Minute).Seconds())
	return func(ctx context.Context, protocol, channelID, model, instructions, original string) (string, string, error) {
		result, err := translationCaller.Call(ctx, channelID, llmgate.Prompt{
			Model: model, System: instructions, MaxTokens: 8192, ModelMode: llmgate.ModelMapped,
			ChannelKind: scheduler.ChannelKind(protocol),
			Messages:    []llmgate.PromptMessage{{Role: "user", Content: original}},
			Metadata:    llmgate.CallMetadata{APIType: "skill_translation"},
		})
		if err != nil {
			return "", "", err
		}
		if result.StopReason == "max_tokens" {
			return "", "", errors.New("译文达到模型输出上限，未保存不完整的译文")
		}
		return result.Text, result.ChannelName, nil
	}
}
