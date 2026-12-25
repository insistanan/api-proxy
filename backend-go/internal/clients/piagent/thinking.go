package piagent

import (
	"encoding/json"
	"fmt"
	"maps"
)

// ConfiguredThinkingLevels 合并 models.json 的最终覆盖层，不修改配置草稿。
// 这里只解析已配置模型；内置和扩展模型的最终能力仍由 Pi RPC 核实。
func ConfiguredThinkingLevels(model ModelConfig, raw json.RawMessage) ([]string, error) {
	if len(raw) > 0 {
		var override ModelConfig
		if err := json.Unmarshal(raw, &override); err != nil {
			return nil, fmt.Errorf("解析模型 %s 的 modelOverrides 失败：%w", model.ID, err)
		}
		if override.Reasoning != nil {
			model.Reasoning = override.Reasoning
		}
		if override.ThinkingLevelMap != nil {
			merged := make(map[string]*string, len(model.ThinkingLevelMap)+len(override.ThinkingLevelMap))
			maps.Copy(merged, model.ThinkingLevelMap)
			maps.Copy(merged, override.ThinkingLevelMap)
			model.ThinkingLevelMap = merged
		}
	}
	return supportedThinkingLevels(model), nil
}

// ThinkingLevels 是 Pi 的等级顺序；default 属于编排策略，不是 Pi 等级。
var ThinkingLevels = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// supportedThinkingLevels 与 Pi 1.10 的模型能力规则一致。扩展等级必须显式启用。
func supportedThinkingLevels(model ModelConfig) []string {
	if model.Reasoning == nil || !*model.Reasoning {
		return []string{"off"}
	}
	levels := make([]string, 0, len(ThinkingLevels))
	for _, level := range ThinkingLevels {
		mapped, exists := model.ThinkingLevelMap[level]
		if exists && mapped == nil {
			continue
		}
		if (level == "xhigh" || level == "max") && !exists {
			continue
		}
		levels = append(levels, level)
	}
	return levels
}
