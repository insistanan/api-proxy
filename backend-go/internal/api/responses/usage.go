package responses

import (
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// prepareResponsesUsageRequestBody 返回用于客户端 usage 修正的请求体。
//
// provider 在压缩/完整历史边界上会从实际上游请求中删除 previous_response_id，
// 但 handler 仍保留原始客户端请求体用于会话持久化和响应转换。若这里继续使用原始
// 请求体，usage 处理会把已经切断的边界误判为链式增量，从而跳过缓存剥离和本地
// 上下文规模校正，客户端就会在压缩后继续看到旧的上下文占用。
func prepareResponsesUsageRequestBody(requestBody []byte, historyBoundary bool) ([]byte, error) {
	if !historyBoundary || !hasPreviousResponseID(requestBody) {
		return requestBody, nil
	}
	trimmed, err := sjson.DeleteBytes(requestBody, "previous_response_id")
	if err != nil {
		return nil, fmt.Errorf("删除 usage 修正请求体中的 previous_response_id 失败: %w", err)
	}
	return trimmed, nil
}

func hasPreviousResponseID(requestBody []byte) bool {
	if len(requestBody) == 0 {
		return false
	}
	return strings.TrimSpace(gjson.GetBytes(requestBody, "previous_response_id").String()) != ""
}

// isCodexResponsesRequest 判断请求是否带有 Codex 专用的 client_metadata。
// Codex 的 input_tokens 可能包含服务端注入的工具定义、缓存上下文和内部历史，
// 不能用代理对请求体的近似估算覆盖上游 usage；否则客户端会看到远小于真实值的上下文，
// 自动压缩永远不会按真实窗口触发。
func isCodexResponsesRequest(requestBody []byte) bool {
	if len(requestBody) == 0 {
		return false
	}

	var request struct {
		ClientMetadata map[string]json.RawMessage `json:"client_metadata"`
	}
	if err := json.Unmarshal(requestBody, &request); err != nil {
		return false
	}

	for _, key := range []string{
		"x-codex-window-id",
		"x-codex-installation-id",
		"x-codex-turn-metadata",
	} {
		raw, exists := request.ClientMetadata[key]
		if !exists {
			continue
		}
		value := strings.TrimSpace(string(raw))
		if value != "" && value != "null" && value != `""` {
			return true
		}
	}
	return false
}

// estimateResponsesInputForClient 仅在请求体代表本次完整上下文时提供安全估算。
// previous_response_id 的 input 只是一轮增量，Codex 请求还可能由服务端注入工具
// 定义和内部历史；这两类都不能拿本地 request body 冒充全量 input_tokens。
func estimateResponsesInputForClient(requestBody []byte) (int, bool) {
	if hasPreviousResponseID(requestBody) || isCodexResponsesRequest(requestBody) {
		return 0, false
	}
	estimated := tokenusage.SafeEstimatedInputTokens(tokenusage.EstimateResponsesRequestTokens(requestBody))
	if estimated <= 0 {
		return 0, false
	}
	return estimated, true
}

func patchResponsesUsage(resp *types.ResponsesResponse, requestBody []byte, envCfg *config.EnvConfig) {
	u := &resp.Usage
	hasCache := u.CacheReadInputTokens > 0 || u.CacheCreationInputTokens > 0 || u.CacheCreation5mInputTokens > 0 || u.CacheCreation1hInputTokens > 0
	beforeInput, beforeOutput := u.InputTokens, u.OutputTokens
	empty := beforeInput == 0 && beforeOutput == 0 && u.TotalTokens == 0 && !hasCache
	patch := completeUsageCounts(requestBody, &u.InputTokens, &u.OutputTokens, u.TotalTokens, hasCache, func() int {
		return estimateResponsesOutputFromItems(resp.Output)
	})
	if patch.total {
		u.TotalTokens = u.InputTokens + u.OutputTokens
	}

	if envCfg.Current().EnableResponseLogs {
		if empty {
			log.Printf("[Responses-Token] 上游无Usage, 本地估算: input=%d, output=%d", u.InputTokens, u.OutputTokens)
			return
		}
		if patch.input || patch.output {
			log.Printf("[Responses-Token] 缺失统计补全: InputTokens=%d->%d, OutputTokens=%d->%d",
				beforeInput, u.InputTokens, beforeOutput, u.OutputTokens)
		}
		log.Printf("[Responses-Token] InputTokens=%d, OutputTokens=%d, TotalTokens=%d, CacheCreation=%d, CacheRead=%d, CacheCreation5m=%d, CacheCreation1h=%d, CacheTTL=%s",
			u.InputTokens, u.OutputTokens, u.TotalTokens, u.CacheCreationInputTokens, u.CacheReadInputTokens,
			u.CacheCreation5mInputTokens, u.CacheCreation1hInputTokens, u.CacheTTL)
	}
}

type usageCountPatch struct{ input, output, total bool }

func completeUsageCounts(requestBody []byte, input, output *int, total int, reportedInput bool, estimateOutput func() int) (patch usageCountPatch) {
	if *input <= 0 && !reportedInput {
		if estimate, ok := estimateResponsesInputForClient(requestBody); ok {
			*input, patch.input = estimate, true
		}
	}
	if *output <= 0 {
		*output, patch.output = estimateOutput(), true
	}
	patch.total = patch.input || patch.output || total == 0 && (*input > 0 || *output > 0)
	return patch
}

// estimateResponsesOutputFromItems 从 ResponsesItem 的语义字段估算输出 token。
// 该函数只用于上游漏报/错报时给客户端做有限补全，不是计费数据源。尤其不能
// 把完整 response.completed JSON envelope 当作正文估算，否则 envelope 的 id、
// status、usage 等控制字段会被误算成模型输出。
func estimateResponsesOutputFromItems(output []types.ResponsesItem) int {
	total := 0
	for _, item := range output {
		switch item.Type {
		case "message", "text":
			total += estimateResponsesContentTokens(item.Content)
		case "reasoning":
			total += estimateResponsesContentTokens(item.Summary)
			total += estimateResponsesContentTokens(item.Content)
		case "function_call", "custom_tool_call", "tool_search_call":
			total += estimateResponsesStringTokens(item.Name)
			total += estimateResponsesStringTokens(item.Arguments)
			if item.Type == "custom_tool_call" {
				total += estimateResponsesContentTokens(item.Content)
			}
		case "function_call_output", "custom_tool_call_output", "tool_search_output", "tool_result":
			total += estimateResponsesContentTokens(item.Content)
			if item.Type == "tool_search_output" {
				total += estimateResponsesContentTokens(item.Tools)
			}
		default:
			total += estimateResponsesContentTokens(item.Content)
			total += estimateResponsesContentTokens(item.Summary)
			total += estimateResponsesStringTokens(item.Arguments)
			total += estimateResponsesContentTokens(item.Tools)
		}

		if item.ToolUse != nil {
			total += estimateResponsesStringTokens(item.ToolUse.Name)
			total += estimateResponsesContentTokens(item.ToolUse.Input)
		}
	}
	return total
}

func estimateResponsesStringTokens(value string) int {
	if strings.TrimSpace(value) == "" {
		return 0
	}
	return tokenusage.EstimateTokens(value)
}

func estimateResponsesContentTokens(content interface{}) int {
	if content == nil {
		return 0
	}
	if text, ok := content.(string); ok {
		return estimateResponsesStringTokens(text)
	}

	blocks := visionmedia.NormalizeContentBlocks(content)
	if len(blocks) > 0 {
		total := 0
		for _, block := range blocks {
			if text, ok := visionmedia.ExtractTextFromBlock(block); ok {
				total += estimateResponsesStringTokens(text)
				continue
			}
			data, err := json.Marshal(block)
			if err == nil {
				total += tokenusage.EstimateTokens(string(data))
			}
		}
		return total
	}

	data, err := json.Marshal(content)
	if err != nil || string(data) == "null" {
		return 0
	}
	return tokenusage.EstimateTokens(string(data))
}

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
		InputTokens:                int(number(tokenusage.FieldInputTokens)),
		OutputTokens:               int(number(tokenusage.FieldOutputTokens)),
		TotalTokens:                int(number("total_tokens")),
		CacheCreationInputTokens:   int(creation),
		CacheReadInputTokens:       int(read),
		CacheCreation5mInputTokens: int(cache5m),
		CacheCreation1hInputTokens: int(cache1h),
		HasClaudeCache:             creation > 0 || read > 0 || cache5m > 0 || cache1h > 0,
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

// reportedUpstreamUsage 按上游协议读取原始回包（或流式 chunk）里的 usage，
// 用于补回转换时丢失的输入总量；Claude 上游的 input 本就按未缓存口径上报，不需要补。
func reportedUpstreamUsage(upstreamType string, body []byte) *types.Usage {
	switch upstreamType {
	case converters.ResponsesUpstreamResponses, converters.ResponsesUpstreamOpenAI:
		return tokenusage.ExtractJSONUsage(body)
	case converters.ResponsesUpstreamGemini:
		return tokenusage.ExtractGeminiUsage(body)
	default:
		return nil
	}
}

// openAICachedTokensFromUsageMap 读取 OpenAI 格式的缓存命中量。
// Anthropic 的 cache_read_input_tokens 语义不同（input_tokens 已扣除缓存），不在此列。
func openAICachedTokensFromUsageMap(usage map[string]interface{}) int {
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details"} {
		details, ok := usage[key].(map[string]interface{})
		if !ok {
			continue
		}
		if cached, ok := details["cached_tokens"].(float64); ok && cached > 0 {
			return int(cached)
		}
	}
	return 0
}

// openAICacheLooksAccumulated 判断 OpenAI 格式的 cached_tokens 是否是跨请求累积值。
//
// OpenAI 语义下 input_tokens 已经包含缓存命中部分，cached_tokens 必须是它的子集。
// 累积式上游（grok-4.6 等）把 cached_tokens 当成跨请求单调递增的命中总量上报，很快
// 就会超过本次 input_tokens。该不等式是自证的：不依赖本地估算，也不依赖请求是否
// 携带 previous_response_id，因此链式增量请求同样可以用它判断缓存字段的语义。
//
// inputTokens <= 0 时无从比较（上游漏报），按“无法判定”处理，保留上游原值。
func openAICacheLooksAccumulated(cachedTokens, inputTokens int) bool {
	return cachedTokens > 0 && inputTokens > 0 && cachedTokens > inputTokens
}

func usageMapHasAccumulatedOpenAICache(usage map[string]interface{}) bool {
	return openAICacheLooksAccumulated(openAICachedTokensFromUsageMap(usage), usageTokenCount(usage, "input_tokens"))
}

func responsesUsageHasAccumulatedOpenAICache(usage *types.ResponsesUsage) bool {
	if usage == nil || usage.InputTokensDetails == nil {
		return false
	}
	return openAICacheLooksAccumulated(usage.InputTokensDetails.CachedTokens, usage.InputTokens)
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

// contextDetailsInputTokensFromUsageMap 读取上游明确给出的当前上下文输入量。
//
// 部分 OpenAI 兼容上游（例如 Grok）把 usage.input_tokens 用作累计计费用量，
// 同时在 context_details.input_tokens 中给出本次请求实际占用的上下文。该字段
// 比代理根据请求体做的估算可靠，且不影响 usage 原始值的计费与指标用途。
func contextDetailsInputTokensFromUsageMap(usage map[string]interface{}) (int, bool) {
	details, ok := usage["context_details"].(map[string]interface{})
	if !ok {
		return 0, false
	}
	value, ok := details["input_tokens"].(float64)
	if !ok || value <= 0 || value != float64(int(value)) {
		return 0, false
	}
	return int(value), true
}

// 服务端给出的当前上下文优先；链式与 Codex 请求的正文无法代表全量上下文。
// 返回值只用于客户端，计费仍使用调用方预先采集的上游数据。
func correctedClientInput(rawUsage map[string]interface{}, requestBody []byte, input, cached int, envCfg *config.EnvConfig, logLabel string) (int, bool) {
	enableLog := envCfg != nil && envCfg.Current().EnableResponseLogs
	if contextInput, ok := contextDetailsInputTokensFromUsageMap(rawUsage); ok {
		if enableLog && input != contextInput {
			log.Printf("[%s] 使用上游 context_details.input_tokens: %d -> %d（仅改下发值）", logLabel, input, contextInput)
		}
		return contextInput, true
	}
	if envCfg == nil || !envCfg.CorrectResponsesInputTokens || len(requestBody) == 0 || hasPreviousResponseID(requestBody) || isCodexResponsesRequest(requestBody) {
		return 0, false
	}
	corrected, changed := tokenusage.SanityCheckedInputTokensForRequest(
		requestBody, tokenusage.EstimateResponsesRequestTokens(requestBody), input, cached,
	)
	if changed && enableLog {
		log.Printf("[%s] 上游 input_tokens 错报校正: %d -> %d（本地估算，仅改下发值）", logLabel, input, corrected)
	}
	return corrected, changed
}

// upstreamCachedTokensFromUsageMap 汇总 usage 里上游单独回报的缓存 token 总量。
// 注意本函数在累积式缓存剥离之后调用：OpenAI 的 cached_tokens 派生字段此时已被删除，
// 剩下的只有 Claude 原生缓存字段（真实的本次缓存命中/创建量）。
func upstreamCachedTokensFromUsageMap(usage map[string]interface{}) int {
	total := 0
	for _, key := range []string{
		"cache_read_input_tokens",
		"cache_creation_input_tokens",
		"cache_creation_5m_input_tokens",
		"cache_creation_1h_input_tokens",
	} {
		if v, ok := usage[key].(float64); ok && v > 0 {
			total += int(v)
		}
	}
	return total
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

func correctedResponseUsage(resp *types.ResponsesResponse, requestBody []byte, envCfg *config.EnvConfig) types.ResponsesUsage {
	client := resp.Usage
	raw, _ := resp.Extra["usage"].(map[string]interface{})
	cached := client.CacheReadInputTokens + client.CacheCreationInputTokens + client.CacheCreation5mInputTokens + client.CacheCreation1hInputTokens
	if input, changed := correctedClientInput(raw, requestBody, client.InputTokens, cached, envCfg, "Responses-Token"); changed {
		client.InputTokens, client.TotalTokens = input, input+client.OutputTokens
	}
	return client
}

// stripAccumulatedCacheFromResponse 从非流式 ResponsesResponse 的 usage 里剥离累积式缓存统计。
// 语义同 stripAccumulatedCacheFromCompletedEvent，作用于结构体字段而非 SSE 事件。
func stripAccumulatedCacheFromResponse(resp *types.ResponsesResponse, requestBody []byte) {
	if resp == nil {
		return
	}
	if hasPreviousResponseID(requestBody) && !responsesUsageHasAccumulatedOpenAICache(&resp.Usage) {
		return
	}
	// 有 Claude 原生缓存创建字段说明上游是 Claude，cache_read 是真实当前缓存，保留。
	isClaudeNativeCache := resp.Usage.CacheCreationInputTokens > 0 ||
		resp.Usage.CacheCreation5mInputTokens > 0 ||
		resp.Usage.CacheCreation1hInputTokens > 0
	resp.Usage.InputTokensDetails = nil
	if !isClaudeNativeCache {
		resp.Usage.CacheReadInputTokens = 0
	}
}
