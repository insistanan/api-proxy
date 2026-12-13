package responses

import (
	"encoding/json"
	"log"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

// 失败和达到输出限制的事件也可能报告已消耗用量。
func responsesEventUsage(data map[string]interface{}, kind string, enableLog bool) (bool, bool, responsesStreamUsage) {
	if !isResponsesTerminalType(kind) && kind != "response.failed" {
		return false, false, responsesStreamUsage{}
	}
	response, ok := data["response"].(map[string]interface{})
	if !ok {
		if enableLog {
			log.Printf("[Responses-Stream-Token] %s 事件中无 response 字段", kind)
		}
		return false, false, responsesStreamUsage{}
	}
	usage, ok := response["usage"].(map[string]interface{})
	if !ok {
		if enableLog {
			log.Printf("[Responses-Stream-Token] %s 事件中无 usage 字段", kind)
		}
		return false, false, responsesStreamUsage{}
	}
	usageData := extractResponsesUsageFromMap(usage)
	// 拆分缓存后，未缓存输入可以合法地为 0；是否缺失应看上游原字段。
	rawInput, _ := usage["input_tokens"].(float64)
	needPatch := rawInput <= 0 && !usageData.HasClaudeCache || usageData.OutputTokens <= 0 ||
		usageData.TotalTokens == 0 && (usageData.InputTokens > 0 || usageData.OutputTokens > 0)
	if enableLog {
		log.Printf("[Responses-Stream-Token] %s: InputTokens=%d, OutputTokens=%d, TotalTokens=%d, CacheCreation=%d, CacheRead=%d, HasClaudeCache=%v, 需补全=%v",
			kind, usageData.InputTokens, usageData.OutputTokens, usageData.TotalTokens, usageData.CacheCreationInputTokens, usageData.CacheReadInputTokens, usageData.HasClaudeCache, needPatch)
	}
	return true, needPatch, usageData
}

// extractResponsesUsageFromMap 从 usage map 中提取数据
func extractResponsesUsageFromMap(usage map[string]interface{}) responsesStreamUsage {
	number := func(key string) float64 {
		n, _ := usage[key].(float64)
		return n
	}
	creation := number(tokenusage.FieldCacheCreation)
	read := number(tokenusage.FieldCacheRead)
	hasExplicitCacheRead := read > 0
	cache5m := number(tokenusage.FieldCacheCreation5m)
	cache1h := number(tokenusage.FieldCacheCreation1h)
	data := responsesStreamUsage{
		ResponsesUsage: types.ResponsesUsage{
			InputTokens: int(number(tokenusage.FieldInputTokens)), OutputTokens: int(number(tokenusage.FieldOutputTokens)),
			TotalTokens:              int(number("total_tokens")),
			CacheCreationInputTokens: int(creation), CacheReadInputTokens: int(read),
			CacheCreation5mInputTokens: int(cache5m), CacheCreation1hInputTokens: int(cache1h),
		},
		HasClaudeCache: creation > 0 || read > 0 || cache5m > 0 || cache1h > 0,
	}

	// 检查 input_tokens_details.cached_tokens (OpenAI 格式，不设置 HasClaudeCache)
	openAICachedTokens := openAICachedTokensFromUsageMap(usage)
	if openAICachedTokens > 0 {
		// 仅当 CacheReadInputTokens 未被设置时才使用 OpenAI 的 cached_tokens
		if data.CacheReadInputTokens == 0 {
			data.CacheReadInputTokens = openAICachedTokens
			data.UnattributedCacheInput = tokenusage.UnattributedCacheInput(data.InputTokens, openAICachedTokens)
		}
		// cache_read_input_tokens=0 只是零值占位，不能阻止 OpenAI
		// cached_tokens 的子集拆分；只有明确的非零 Anthropic cache-read
		// 才表示 input_tokens 已经按“未缓存部分”上报。
		// 累积式上游（cached_tokens 超过本次 input_tokens）不满足子集前提，
		// 按子集去减会把上报的输入量压到 0，指标与计费都会失真。
		if !hasExplicitCacheRead && !openAICacheLooksAccumulated(openAICachedTokens, data.InputTokens) {
			// 扣减口径收敛在 tokenusage.UncachedInputTokens；累积守卫是本入口
			// （previous_response_id 链式请求）的职责，留在调用方。
			data.InputTotalTokens = data.InputTokens
			data.InputTokens = tokenusage.UncachedInputTokens(data.InputTokens, openAICachedTokens)
			// cached_tokens 已从 input_tokens 中拆出；total_tokens 也必须
			// 使用同一口径，不能保留包含缓存子集的原始总量。
			data.TotalTokens = data.InputTokens + data.OutputTokens
		}
		// 注意：不设置 HasClaudeCache，因为这是 OpenAI 格式
	}

	// 设置 CacheTTL
	data.CacheTTL = tokenusage.ClaudeCacheTTL(data.CacheCreation5mInputTokens, data.CacheCreation1hInputTokens)

	return data
}

// updateResponsesStreamUsage 更新收集的 usage 数据
func updateResponsesStreamUsage(collected *responsesStreamUsage, usageData responsesStreamUsage) {
	collected.InputTokens = max(collected.InputTokens, usageData.InputTokens)
	collected.OutputTokens = max(collected.OutputTokens, usageData.OutputTokens)
	collected.TotalTokens = max(collected.TotalTokens, usageData.TotalTokens)
	if usageData.CacheCreationInputTokens > 0 {
		collected.CacheCreationInputTokens = usageData.CacheCreationInputTokens
	}
	if usageData.CacheReadInputTokens > 0 {
		collected.CacheReadInputTokens = usageData.CacheReadInputTokens
		collected.UnattributedCacheInput = usageData.UnattributedCacheInput
		collected.InputTotalTokens = usageData.InputTotalTokens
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
	// 传播 HasClaudeCache 标志
	if usageData.HasClaudeCache {
		collected.HasClaudeCache = true
	}
}

// rewriteResponsesCompletedEvent 统一处理结束事件的 JSON 解析、序列化与 SSE 保真。
// 先处理独立 data 行；没有完整结束事件时，再合并连续 data 行中的 JSON 分片。
func rewriteResponsesCompletedEvent(event string, mutate func(map[string]interface{}) bool) (string, bool) {
	found := false
	rewrite := func(payload string) (string, bool) {
		var data map[string]interface{}
		if json.Unmarshal([]byte(payload), &data) != nil || data["type"] != "response.completed" {
			return "", false
		}
		found = true
		response, ok := data["response"].(map[string]interface{})
		if !ok {
			return "", false
		}
		if !mutate(response) {
			return "", false
		}
		encoded, err := json.Marshal(data)
		if err != nil {
			log.Printf("[Responses-Stream-Token] 序列化结束事件失败: %v", err)
			return "", false
		}
		return string(encoded), true
	}
	rewritten, changed := codec.RewriteSSEDataLines(event, rewrite)
	if found {
		return rewritten, changed
	}

	lines := strings.Split(event, "\n")
	for start := 0; start < len(lines); start++ {
		if _, ok := codec.ParseSSEDataLine(lines[start]); !ok {
			continue
		}
		end := start
		var payload strings.Builder
		for end < len(lines) {
			part, ok := codec.ParseSSEDataLine(lines[end])
			if !ok {
				break
			}
			payload.WriteString(part)
			end++
		}
		if end-start > 1 {
			if encoded, ok := rewrite(payload.String()); ok {
				rebuilt := append([]string{}, lines[:start]...)
				rebuilt = append(rebuilt, codec.SSEDataLinePrefix+encoded)
				rebuilt = append(rebuilt, lines[end:]...)
				return strings.Join(rebuilt, "\n"), true
			}
		}
		start = end - 1
	}
	return event, false
}

func patchCompletedUsage(usage map[string]interface{}, requestBody []byte, outputTokens int, collected *responsesStreamUsage, envCfg *config.EnvConfig) bool {
	originalInput, originalOutput := collected.InputTokens, collected.OutputTokens
	rawInput := usageTokenCount(usage, "input_tokens")
	patch := completeUsageCounts(requestBody, &collected.InputTokens, &collected.OutputTokens,
		usageTokenCount(usage, "total_tokens"), rawInput > 0 || collected.HasClaudeCache, func() int { return outputTokens })
	if patch.input {
		rawInput = collected.InputTokens
		usage["input_tokens"] = rawInput
	}
	if patch.output {
		usage["output_tokens"] = outputTokens
	}
	if patch.total {
		collected.TotalTokens = collected.InputTokens + collected.OutputTokens
		// 下发事件使用上游输入口径；采集值可能已拆分缓存，不能混用。
		usage["total_tokens"] = rawInput + collected.OutputTokens
	}
	if (patch.input || patch.output) && envCfg.Current().EnableResponseLogs && envCfg.ShouldLog("debug") {
		log.Printf("[Responses-Stream-Token] 缺失统计补全: InputTokens=%d->%d, OutputTokens=%d->%d",
			originalInput, collected.InputTokens, originalOutput, collected.OutputTokens)
	}
	return patch.total
}

// usageTokenCount 同时读取 JSON 解码后的 float64 和本地补全写入的 int，
// 让多个修正规则可共享同一份 map，避免每条规则之间重新编解码 JSON。
func usageTokenCount(usage map[string]interface{}, key string) int {
	switch value := usage[key].(type) {
	case float64:
		return int(value)
	case int:
		return value
	default:
		return 0
	}
}

func stripCompletedCache(usage map[string]interface{}, chained bool) bool {
	_, hasCache := usage["cache_read_input_tokens"]
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details"} {
		if details, ok := usage[key].(map[string]interface{}); ok {
			_, cached := details["cached_tokens"]
			hasCache = hasCache || cached
		}
	}
	if !hasCache {
		return false
	}
	if chained && !usageMapHasAccumulatedOpenAICache(usage) {
		return false
	}
	changed := false
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details"} {
		if _, exists := usage[key]; exists {
			delete(usage, key)
			changed = true
		}
	}
	_, creation := usage["cache_creation_input_tokens"]
	_, creation5m := usage["cache_creation_5m_input_tokens"]
	_, creation1h := usage["cache_creation_1h_input_tokens"]
	if _, exists := usage["cache_read_input_tokens"]; exists && !creation && !creation5m && !creation1h {
		delete(usage, "cache_read_input_tokens")
		changed = true
	}
	return changed
}

// finalizeResponsesCompletedUsage 按固定顺序修改客户端副本，只编解码一次 JSON。
// 原始用量已由调用方采集；上下文校正只影响下发值，不回写计费与指标。
func finalizeResponsesCompletedUsage(event string, requestBody []byte, outputTokens int, collected *responsesStreamUsage, hasUsage, needPatch, native bool, envCfg *config.EnvConfig) string {
	rewritten, _ := rewriteResponsesCompletedEvent(event, func(response map[string]interface{}) bool {
		usage, ok := response["usage"].(map[string]interface{})
		changed := false
		if !hasUsage {
			inputTokens, _ := estimateResponsesInputForClient(requestBody)
			usage = map[string]interface{}{
				"input_tokens": inputTokens, "output_tokens": outputTokens, "total_tokens": inputTokens + outputTokens,
			}
			response["usage"] = usage
			collected.InputTokens, collected.OutputTokens = inputTokens, outputTokens
			collected.TotalTokens = inputTokens + outputTokens
			changed = true
		} else if ok && needPatch {
			changed = patchCompletedUsage(usage, requestBody, outputTokens, collected, envCfg)
		}
		if usage == nil {
			return changed
		}
		if native {
			changed = stripCompletedCache(usage, hasPreviousResponseID(requestBody)) || changed
			input, correct := correctedClientInput(usage, requestBody, usageTokenCount(usage, "input_tokens"),
				upstreamCachedTokensFromUsageMap(usage), envCfg, "Responses-Stream-Token")
			if correct {
				usage["input_tokens"], usage["total_tokens"] = input, input+usageTokenCount(usage, "output_tokens")
				changed = true
			}
		}
		return changed
	})
	return rewritten
}
