// Responses 用量转换：统一解析 OpenAI、Claude 与 Gemini 的缓存统计。
package converters

import (
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

// getIntFromMap 从 map 中安全提取整数值
// 支持 float64（JSON 反序列化）和 int/int64（内部构造）两种类型
func getIntFromMap(m map[string]interface{}, key string) (int, bool) {
	switch val := m[key].(type) {
	case float64:
		return int(val), true
	case int:
		return val, true
	case int64:
		return int(val), true
	case int32:
		return int(val), true
	default:
		return 0, false
	}
}

func usageInt(usage map[string]any, fields ...string) int {
	for _, field := range fields {
		if n, ok := getIntFromMap(usage, field); ok {
			return n
		}
	}
	return 0
}

// parseResponsesUsage 解析 Responses API 的 usage 字段
// 完整支持 OpenAI Responses API 的详细 usage 结构
func parseResponsesUsage(usageRaw interface{}) types.ResponsesUsage {
	usage := types.ResponsesUsage{}

	usageMap, ok := usageRaw.(map[string]interface{})
	if !ok {
		return usage
	}

	usage.InputTokens = usageInt(usageMap, "input_tokens", "prompt_tokens")
	usage.OutputTokens = usageInt(usageMap, "output_tokens", "completion_tokens")
	if v, ok := getIntFromMap(usageMap, "total_tokens"); ok {
		usage.TotalTokens = v
	} else {
		usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	}

	// 解析 input_tokens_details（兼容 prompt_tokens_details）
	inputDetailsRaw := usageMap["input_tokens_details"]
	if inputDetailsRaw == nil {
		inputDetailsRaw = usageMap["prompt_tokens_details"]
	}
	if detailsMap, ok := inputDetailsRaw.(map[string]interface{}); ok {
		usage.InputTokensDetails = &types.InputTokensDetails{}
		if v, ok := getIntFromMap(detailsMap, "cached_tokens"); ok {
			v = max(v, 0)
			usage.InputTokensDetails.CachedTokens = v
			usage.CacheReadInputTokens = v
			// OpenAI 的 cached_tokens 是 input_tokens 的子集，扣减口径（含异常回包钳制）
			// 收敛在 tokenusage.UncachedInputTokens。
			usage.InputTotalTokens = usage.InputTokens
			usage.UnattributedCacheInput = tokenusage.UnattributedCacheInput(usage.InputTokens, v)
			usage.InputTokens = tokenusage.UncachedInputTokens(usage.InputTokens, v)
			usage.TotalTokens = usage.InputTokens + usage.OutputTokens
		}
	}

	// 解析 output_tokens_details（兼容 completion_tokens_details）
	outputDetailsRaw := usageMap["output_tokens_details"]
	if outputDetailsRaw == nil {
		outputDetailsRaw = usageMap["completion_tokens_details"]
	}
	if detailsMap, ok := outputDetailsRaw.(map[string]interface{}); ok {
		usage.OutputTokensDetails = &types.OutputTokensDetails{
			ReasoningTokens: usageInt(detailsMap, "reasoning_tokens", "thinking_tokens"),
		}
	}

	return usage
}

// parseClaudeUsage 解析 Claude API 的 usage 字段
// 完整支持 Claude 的缓存统计，包括 TTL 细分 (5m/1h)
// 参考 claude-code-hub 的 extractUsageMetrics 实现
func parseClaudeUsage(usageRaw interface{}) types.ResponsesUsage {
	usage := types.ResponsesUsage{}

	usageMap, ok := usageRaw.(map[string]interface{})
	if !ok {
		return usage
	}

	usage.InputTokens = usageInt(usageMap, "input_tokens")
	usage.OutputTokens = usageInt(usageMap, "output_tokens")
	usage.TotalTokens = usage.InputTokens + usage.OutputTokens
	usage.CacheCreationInputTokens = usageInt(usageMap, "cache_creation_input_tokens")
	usage.CacheCreation5mInputTokens = usageInt(usageMap, "cache_creation_5m_input_tokens")
	usage.CacheCreation1hInputTokens = usageInt(usageMap, "cache_creation_1h_input_tokens")
	usage.CacheReadInputTokens = usageInt(usageMap, "cache_read_input_tokens")
	usage.CacheTTL = tokenusage.ClaudeCacheTTL(usage.CacheCreation5mInputTokens, usage.CacheCreation1hInputTokens)
	if usage.CacheReadInputTokens > 0 {
		usage.InputTokensDetails = &types.InputTokensDetails{CachedTokens: usage.CacheReadInputTokens}
	}

	// 思考明细：Anthropic 的 thinking 已计入 output_tokens，明细放在
	// output_tokens_details.thinking_tokens；Responses 出口统一用 reasoning_tokens。
	if detailsMap, ok := usageMap["output_tokens_details"].(map[string]interface{}); ok {
		if v, ok := getIntFromMap(detailsMap, "thinking_tokens"); ok && v > 0 {
			usage.OutputTokensDetails = &types.OutputTokensDetails{ReasoningTokens: v}
		}
	}

	return usage
}

// parseGeminiUsage 解析 Gemini API 的 usage 字段
// Gemini 使用 promptTokenCount/candidatesTokenCount，需要特殊处理缓存去重
// 参考 claude-code-hub: Gemini 的 promptTokenCount 已包含 cachedContentTokenCount，需要扣除避免重复计费
func parseGeminiUsage(usageRaw interface{}) types.ResponsesUsage {
	usage := types.ResponsesUsage{}

	usageMap, ok := usageRaw.(map[string]interface{})
	if !ok {
		return usage
	}

	updateGeminiResponsesUsage(&usage, types.GeminiUsageMetadata{
		PromptTokenCount:        usageInt(usageMap, "promptTokenCount"),
		CachedContentTokenCount: usageInt(usageMap, "cachedContentTokenCount"),
		CandidatesTokenCount:    usageInt(usageMap, "candidatesTokenCount"),
		ThoughtsTokenCount:      usageInt(usageMap, "thoughtsTokenCount"),
	})
	return usage
}

func updateGeminiResponsesUsage(usage *types.ResponsesUsage, metadata types.GeminiUsageMetadata) {
	// 关键处理：Gemini 的 promptTokenCount 已包含 cachedContentTokenCount，
	// 扣减口径（含异常回包钳制）收敛在 tokenusage.UncachedInputTokens。
	usage.InputTokens = tokenusage.UncachedInputTokens(metadata.PromptTokenCount, metadata.CachedContentTokenCount)
	// candidatesTokenCount 不含 thoughtsTokenCount，合并口径收敛在
	// tokenusage.GeminiOutputTokens；Responses 语义下 output_tokens 含 reasoning。
	usage.OutputTokens = tokenusage.GeminiOutputTokens(metadata.CandidatesTokenCount, metadata.ThoughtsTokenCount)
	usage.TotalTokens = usage.InputTokens + usage.OutputTokens

	// 流式零值尾包仍保留先前的缓存和推理明细；普通响应从零值用量开始。
	if metadata.CachedContentTokenCount > 0 {
		usage.InputTotalTokens = metadata.PromptTokenCount
		usage.UnattributedCacheInput = tokenusage.UnattributedCacheInput(metadata.PromptTokenCount, metadata.CachedContentTokenCount)
		usage.CacheReadInputTokens = metadata.CachedContentTokenCount
		usage.InputTokensDetails = &types.InputTokensDetails{
			CachedTokens: metadata.CachedContentTokenCount,
		}
	}

	// 推理明细。已计入 output_tokens，这里只作拆分展示。
	if metadata.ThoughtsTokenCount > 0 {
		usage.OutputTokensDetails = &types.OutputTokensDetails{
			ReasoningTokens: metadata.ThoughtsTokenCount,
		}
	}
}

// ExtractUsageMetrics 多格式 Token 提取统一入口
// 自动检测并解析 Claude/Gemini/OpenAI 三种格式的 usage
// 参考 claude-code-hub 的 extractUsageMetrics 实现
func ExtractUsageMetrics(usageRaw interface{}) types.ResponsesUsage {
	usageMap, ok := usageRaw.(map[string]interface{})
	if !ok {
		return types.ResponsesUsage{}
	}

	for _, field := range []string{"cache_creation_input_tokens", "cache_read_input_tokens"} {
		if _, present := usageMap[field]; present {
			return parseClaudeUsage(usageMap)
		}
	}

	// 2. 检测 Gemini 格式：有 promptTokenCount
	if _, hasPromptTokenCount := usageMap["promptTokenCount"]; hasPromptTokenCount {
		return parseGeminiUsage(usageRaw)
	}

	// 3. 默认 OpenAI 格式
	return parseResponsesUsage(usageRaw)
}
