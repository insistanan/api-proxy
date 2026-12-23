package clients

import (
	"bytes"
	"encoding/json"
	"slices"
)

func codexEntryFieldMap(entry codexCatalogModelEntry) (map[string]json.RawMessage, error) {
	encoded, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func codexInputModalities(supportsImage bool) []string {
	if supportsImage {
		return []string{"text", "image"}
	}
	return []string{"text"}
}

// buildCodexModelEntry 基于用户输入与固定骨架生成完整条目；messages 为从内置清单复制的指令模板。
// 固定骨架决策：supports_search_tool=false（web_search 是 OpenAI 特有工具，第三方模型默认不启用）、
// priority=99（自定义模型排在内置模型之后）、推理档位固定 low/high/max、默认档位 high。
func buildCodexModelEntry(input codexModelUpsertInput, messages json.RawMessage) codexCatalogModelEntry {
	displayName := input.DisplayName
	if displayName == "" {
		displayName = input.Slug
	}
	reasoningLevel := input.DefaultReasoningLevel
	if reasoningLevel == "" {
		reasoningLevel = "high"
	}
	reasoningLevels, _ := codexReasoningLevelsWithPersistent(codexDefaultReasoningLevels, input.SupportsPersistent)
	tools := []string{}
	if input.SupportsPersistent {
		tools = append(tools, codexClockToolName)
	}
	var serviceTiers []codexServiceTier
	var speedTiers []string
	if input.SupportsFast {
		serviceTiers = []codexServiceTier{codexFastServiceTier}
		speedTiers = []string{codexFastSpeedTier}
	}
	return codexCatalogModelEntry{
		Slug:                           input.Slug,
		PreferWebsockets:               false,
		SupportVerbosity:               true,
		DefaultVerbosity:               "low",
		ApplyPatchToolType:             "freeform",
		WebSearchToolType:              "text",
		InputModalities:                codexInputModalities(input.SupportsImage),
		SupportsImageDetailOriginal:    input.SupportsImage,
		TruncationPolicy:               codexTruncationPolicy{Mode: "tokens", Limit: 10000},
		SupportsParallelToolCalls:      true,
		ToolMode:                       nil,
		MultiAgentVersion:              "v2",
		UseResponsesLite:               false,
		IncludeSkillsUsageInstructions: false,
		AutoReviewModelOverride:        nil,
		ContextWindow:                  input.ContextWindow,
		MaxContextWindow:               input.ContextWindow,
		EffectiveContextWindowPercent:  95,
		AutoCompactTokenLimit:          nil,
		CompHash:                       "3000",
		ReasoningSummaryFormat:         "experimental",
		DefaultReasoningSummary:        "none",
		DisplayName:                    displayName,
		Description:                    input.Description,
		DefaultReasoningLevel:          reasoningLevel,
		SupportedReasoningLevels:       reasoningLevels,
		ShellType:                      "shell_command",
		Visibility:                     "list",
		MinimalClientVersion:           "0.144.0",
		SupportedInAPI:                 true,
		AvailabilityNux:                nil,
		Upgrade:                        nil,
		Priority:                       99,
		ExperimentalSupportedTools:     tools,
		SupportsSearchTool:             false,
		AdditionalSpeedTiers:           speedTiers,
		ServiceTiers:                   serviceTiers,
		DefaultServiceTier:             nil,
		SupportsReasoningSummaries:     true,
		ModelMessages:                  messages,
	}
}

func codexReasoningLevelsHas(levels []codexReasoningLevel, effort string) bool {
	return slices.ContainsFunc(levels, func(level codexReasoningLevel) bool { return level.Effort == effort })
}

func codexReasoningLevelsWithPersistent(levels []codexReasoningLevel, enabled bool) ([]codexReasoningLevel, bool) {
	has := codexReasoningLevelsHas(levels, codexPersistentEffort)
	if enabled == has {
		return levels, false
	}
	if enabled {
		next := make([]codexReasoningLevel, 0, len(levels)+1)
		next = append(next, levels...)
		next = append(next, codexPersistentReasoningLevel)
		return next, true
	}
	next := make([]codexReasoningLevel, 0, len(levels))
	for _, level := range levels {
		if level.Effort != codexPersistentEffort {
			next = append(next, level)
		}
	}
	return next, true
}

func codexFastTiers(existingService []codexServiceTier, existingSpeed []string, enabled bool) ([]codexServiceTier, []string) {
	service := reconcileFastTiers(existingService,
		func(tier codexServiceTier) bool { return codexIsFastTierID(tier.ID) }, codexFastServiceTier, enabled)
	speed := reconcileFastTiers(existingSpeed, codexIsFastTierID, codexFastSpeedTier, enabled)
	return service, speed
}

func reconcileFastTiers[T any](existing []T, isFast func(T) bool, fallback T, enabled bool) []T {
	tiers := make([]T, 0, len(existing)+1)
	hasFast := false
	for _, tier := range existing {
		if isFast(tier) {
			if enabled {
				tiers = append(tiers, tier)
				hasFast = true
			}
			continue
		}
		tiers = append(tiers, tier)
	}
	if enabled && !hasFast {
		tiers = append(tiers, fallback)
	}
	return tiers
}

func mergeCodexPersistentMessages(raw json.RawMessage, builtin *codexBuiltinCatalog) json.RawMessage {
	extra := builtin.persistentMessages()
	if len(extra) == 0 {
		return raw
	}
	var messages map[string]json.RawMessage
	if err := json.Unmarshal(raw, &messages); err != nil || messages == nil {
		return raw
	}
	changed := false
	for key, value := range extra {
		if !codexJSONHasValue(messages[key]) {
			messages[key] = value
			changed = true
		}
	}
	if !changed {
		return raw
	}
	encoded, err := json.Marshal(messages)
	if err != nil {
		return raw
	}
	return encoded
}

func codexJSONHasValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func ensureCodexExperimentalTool(raw json.RawMessage, tool string) ([]string, bool) {
	var tools []string
	if codexJSONHasValue(raw) {
		if err := json.Unmarshal(raw, &tools); err != nil {
			return nil, false
		}
	}
	if slices.Contains(tools, tool) {
		return tools, false
	}
	return append(tools, tool), true
}
