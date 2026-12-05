// 本文件负责从上游 SSE 事件里"读出" usage：判定事件是否带 usage、是否需要修补，
// 提取各类 token 字段并累积到 CollectedUsageData，以及隐式缓存读取的推断。
// 修补（写回）侧在 stream_usage_patch.go。
package messages

import (
	"encoding/json"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"log"
	"strings"
)

// updateCollectedUsage 更新收集的 usage 数据
func updateCollectedUsage(collected *CollectedUsageData, usageData CollectedUsageData) {
	// 每个事件的 iterations 是累计快照，替换而非累加，避免 SSE 重复计费。
	if len(usageData.Iterations) > 0 {
		collected.Iterations = usageData.Iterations
	}
	if usageData.InputTokens > collected.InputTokens {
		collected.InputTokens = usageData.InputTokens
	}
	if usageData.OutputTokens > collected.OutputTokens {
		collected.OutputTokens = usageData.OutputTokens
	}
	if usageData.CacheCreationInputTokens > 0 {
		collected.CacheCreationInputTokens = usageData.CacheCreationInputTokens
	}
	if usageData.CacheReadInputTokens > 0 {
		collected.CacheReadInputTokens = usageData.CacheReadInputTokens
	}
	if usageData.CacheCreation5mInputTokens > 0 {
		collected.CacheCreation5mInputTokens = usageData.CacheCreation5mInputTokens
	}
	if usageData.CacheCreation1hInputTokens > 0 {
		collected.CacheCreation1hInputTokens = usageData.CacheCreation1hInputTokens
	}
	if usageData.CacheTTL != "" {
		collected.CacheTTL = usageData.CacheTTL
	}
	if usageData.InputTotalTokens > 0 {
		collected.InputTotalTokens = usageData.InputTotalTokens
	}
}

// CheckEventUsageStatus 检测事件是否包含 usage 字段
func CheckEventUsageStatus(event string, enableLog bool) (bool, bool, bool, CollectedUsageData) {
	for _, line := range strings.Split(event, "\n") {
		jsonStr, isData := codec.ParseSSEDataLine(line)
		if !isData {
			continue
		}

		var data map[string]interface{}
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			continue
		}

		return CheckEventUsageStatusFromData(data, enableLog)
	}
	return false, false, false, CollectedUsageData{}
}

// CheckEventUsageStatusFromData 检测已解析事件中是否包含 usage 字段。
func CheckEventUsageStatusFromData(data map[string]interface{}, enableLog bool) (bool, bool, bool, CollectedUsageData) {
	for _, object := range tokenusage.UsageObjectsInEvent(data) {
		hasUsage, needInputPatch, needOutputPatch := checkUsageFieldsWithPatch(object.Object)
		if !hasUsage {
			continue
		}
		if enableLog {
			logUsageDetection(object.Location, object.Object, needInputPatch || needOutputPatch)
		}
		return true, needInputPatch, needOutputPatch, extractUsageFromMap(object.Object)
	}
	return false, false, false, CollectedUsageData{}
}

// checkUsageFieldsWithPatch 检查 usage 对象是否包含 token 字段。
func checkUsageFieldsWithPatch(usage map[string]interface{}) (bool, bool, bool) {
	if iterations, ok := usage[tokenusage.FieldIterations].([]interface{}); ok && len(iterations) > 0 {
		return true, false, false
	}
	inputTokens, hasInput := usage[tokenusage.FieldInputTokens]
	outputTokens, hasOutput := usage[tokenusage.FieldOutputTokens]
	if !hasInput && !hasOutput {
		return false, false, false
	}

	needInputPatch := false
	needOutputPatch := false

	cacheRead := tokenusage.TokenValue(usage, tokenusage.FieldCacheRead)
	if cacheRead <= 0 {
		cacheRead = tokenusage.CachedTokens(usage)
	}
	hasCacheTokens := tokenusage.AnthropicCachedInputTokens(
		cacheRead,
		tokenusage.TokenValue(usage, tokenusage.FieldCacheCreation),
		tokenusage.TokenValue(usage, tokenusage.FieldCacheCreation5m),
		tokenusage.TokenValue(usage, tokenusage.FieldCacheCreation1h),
	) > 0

	if hasInput {
		if inputTokens == nil {
			// input_tokens 为 nil 时需要修补
			needInputPatch = true
		} else if v, ok := inputTokens.(float64); ok && v <= 1 && !hasCacheTokens {
			needInputPatch = true
		}
	}
	if hasOutput {
		if v, ok := outputTokens.(float64); ok && v <= 1 {
			needOutputPatch = true
		}
	}
	return true, needInputPatch, needOutputPatch
}

// extractUsageFromMap 从 usage map 中提取 token 数据
func extractUsageFromMap(usage map[string]interface{}) CollectedUsageData {
	var data CollectedUsageData
	if iterations, ok := usage[tokenusage.FieldIterations].([]interface{}); ok {
		for _, raw := range iterations {
			if item, ok := raw.(map[string]interface{}); ok {
				data.Iterations = append(data.Iterations, types.UsageIteration{Usage: types.Usage{
					InputTokens: tokenusage.TokenValue(item, tokenusage.FieldInputTokens), OutputTokens: tokenusage.TokenValue(item, tokenusage.FieldOutputTokens),
					CacheReadInputTokens: tokenusage.TokenValue(item, tokenusage.FieldCacheRead), CacheCreationInputTokens: tokenusage.TokenValue(item, tokenusage.FieldCacheCreation),
					CacheCreation5mInputTokens: tokenusage.TokenValue(item, tokenusage.FieldCacheCreation5m), CacheCreation1hInputTokens: tokenusage.TokenValue(item, tokenusage.FieldCacheCreation1h),
				}})
			}
		}
	}

	data.InputTokens = tokenusage.TokenValue(usage, tokenusage.FieldInputTokens)
	data.OutputTokens = tokenusage.TokenValue(usage, tokenusage.FieldOutputTokens)
	data.CacheCreationInputTokens = tokenusage.TokenValue(usage, tokenusage.FieldCacheCreation)
	data.CacheReadInputTokens = tokenusage.TokenValue(usage, tokenusage.FieldCacheRead)
	if data.CacheReadInputTokens == 0 {
		data.CacheReadInputTokens = tokenusage.CachedTokens(usage)
	}

	data.CacheCreation5mInputTokens = tokenusage.TokenValue(usage, tokenusage.FieldCacheCreation5m)
	data.CacheCreation1hInputTokens = tokenusage.TokenValue(usage, tokenusage.FieldCacheCreation1h)

	data.CacheTTL = tokenusage.ClaudeCacheTTL(data.CacheCreation5mInputTokens, data.CacheCreation1hInputTokens)

	return data
}

// logUsageDetection 统一格式输出 usage 检测日志
func logUsageDetection(location string, usage map[string]interface{}, needPatch bool) {
	inputTokens := usage["input_tokens"]
	outputTokens := usage["output_tokens"]
	cacheCreation, _ := usage["cache_creation_input_tokens"].(float64)
	cacheRead, _ := usage["cache_read_input_tokens"].(float64)

	log.Printf("[Messages-Stream-Token] %s: InputTokens=%v, OutputTokens=%v, CacheCreation=%.0f, CacheRead=%.0f, 需补全=%v",
		location, inputTokens, outputTokens, cacheCreation, cacheRead, needPatch)
}

// HasEventWithUsage 检查事件是否包含 usage 字段
func HasEventWithUsage(event string) bool {
	for line := range strings.SplitSeq(event, "\n") {
		jsonStr, isData := codec.ParseSSEDataLine(line)
		if !isData {
			continue
		}

		var data map[string]interface{}
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			continue
		}

		if _, ok := tokenusage.FirstUsageObject(data); ok {
			return true
		}
	}
	return false
}

// ExtractInputTokensFromEvent 从 SSE 事件中提取 input_tokens
// 支持 message_start 事件的 message.usage.input_tokens 和顶层 usage.input_tokens
func ExtractInputTokensFromEvent(event string) int {
	for _, line := range strings.Split(event, "\n") {
		jsonStr, isData := codec.ParseSSEDataLine(line)
		if !isData {
			continue
		}

		var data map[string]interface{}
		if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
			continue
		}

		// message_start 先看 message.usage，message_delta 再看顶层 usage。
		if usage, ok := tokenusage.MessageUsage(data); ok {
			if v := tokenusage.TokenValue(usage, tokenusage.FieldInputTokens); v > 0 {
				return v
			}
		}
		if usage, ok := tokenusage.TopLevelUsage(data); ok {
			if v := tokenusage.TokenValue(usage, tokenusage.FieldInputTokens); v > 0 {
				return v
			}
		}
	}
	return 0
}
