// Chat → Responses 非流式转换与工具输出构造。
package converters

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

func classifyChatToolCall(name string, callID string, arguments string, toolContext map[string]customToolSpec) (string, string, string, string, string, interface{}) {
	item := restoreResponseToolIdentity(types.ResponsesItem{Type: "function_call", Name: name}, toolContext)
	var argumentValue interface{} = arguments
	prefix := "fc_"
	switch item.Type {
	case "custom_tool_call":
		prefix, argumentValue = "ctc_", gjson.Get(arguments, "input").String()
	case "tool_search_call":
		prefix, argumentValue = "tsc_", gjson.Parse(arguments).Value()
	}
	return prefix + callID, item.Type, item.Name, item.Namespace, item.Execution, argumentValue
}

func buildChatToolCallOutputItem(callID string, name string, arguments string, toolContext map[string]customToolSpec) map[string]interface{} {
	itemID, itemType, itemName, namespace, execution, argumentValue := classifyChatToolCall(name, callID, arguments, toolContext)
	item := map[string]interface{}{
		"id":      itemID,
		"type":    itemType,
		"status":  "completed",
		"call_id": callID,
	}

	switch itemType {
	case "custom_tool_call":
		item["name"] = itemName
		item["input"] = argumentValue
	case "tool_search_call":
		item["execution"] = execution
		item["arguments"] = argumentValue
	default:
		item["name"] = itemName
		item["arguments"] = argumentValue
		if namespace != "" {
			item["namespace"] = namespace
		}
	}

	return item
}

// ConvertOpenAIChatToResponsesNonStream 将 OpenAI Chat Completions 响应转换为 Responses 格式（非流式）
func ConvertOpenAIChatToResponsesNonStream(_ context.Context, _ string, originalRequestRawJSON, requestRawJSON, rawJSON []byte, _ *any, toolContexts ...*ResponseToolContext) (string, error) {
	if err := contract.ValidateResponse("openai", rawJSON); err != nil {
		return "", err
	}
	root := gjson.ParseBytes(rawJSON)
	toolContext := responseTools(originalRequestRawJSON, toolContexts...)

	// 基础响应模板
	out := `{"id":"","object":"response","created_at":0,"status":"completed","background":false,"error":null,"incomplete_details":null,"output":[],"usage":{"input_tokens":0,"input_tokens_details":{"cached_tokens":0},"output_tokens":0,"output_tokens_details":{},"total_tokens":0}}`

	// 提取基本字段
	responseID := root.Get("id").String()
	if responseID == "" {
		responseID = fmt.Sprintf("resp_%d", time.Now().UnixNano())
	}
	createdAt := root.Get("created").Int()
	if createdAt == 0 {
		createdAt = time.Now().Unix()
	}

	out = mustSet(out, "id", responseID)
	out = mustSet(out, "created_at", createdAt)

	out = injectOriginalRequestFields(out, originalRequestRawJSON)

	// 解析 choices
	choices := root.Get("choices")

	var outputs []interface{}
	var textBuf strings.Builder
	var reasoningBuf strings.Builder

	for _, choice := range choices.Array() {
		message := choice.Get("message")
		if !message.Exists() {
			continue
		}

		// 处理 reasoning_content
		if reasoning := message.Get("reasoning_content"); reasoning.Exists() && reasoning.String() != "" {
			reasoningBuf.WriteString(reasoning.String())
		}

		// 处理 content
		if content := message.Get("content"); content.Exists() && content.String() != "" {
			textBuf.WriteString(content.String())
		}

		// 处理 tool_calls
		if toolCalls := message.Get("tool_calls"); toolCalls.Exists() && toolCalls.IsArray() {
			for _, tc := range toolCalls.Array() {
				callID := tc.Get("id").String()
				if callID == "" {
					callID = fmt.Sprintf("call_%d", len(outputs))
				}
				funcName := tc.Get("function.name").String()
				funcArgs := tc.Get("function.arguments").String()
				if _, err := restoreResponseToolItem(types.ResponsesItem{Type: "function_call", Name: funcName, CallID: callID, Arguments: funcArgs}, toolContext); err != nil {
					return "", err
				}
				outputs = append(outputs, buildChatToolCallOutputItem(callID, funcName, funcArgs, toolContext))
			}
		}
	}

	outputs = arrangeResponsesOutputs(outputs, responseID, reasoningBuf.String(), textBuf.String())
	if len(outputs) > 0 {
		out = mustSet(out, "output", outputs)
	}

	// 处理 usage（完整支持多格式详细字段，参考 claude-code-hub）
	if usage := root.Get("usage"); usage.Exists() {
		out = writeChatUsageToResponses(out, usage, reasoningBuf.Len())
	}

	return out, nil
}

// injectOriginalRequestFields 把原始 Responses 请求里的回显字段写入响应模板。
func injectOriginalRequestFields(out string, originalRequestRawJSON []byte) string {
	if originalRequestRawJSON == nil {
		return out
	}
	req := gjson.ParseBytes(originalRequestRawJSON)
	if v := req.Get("instructions"); v.Exists() {
		out = mustSet(out, "instructions", v.String())
	}
	if v := req.Get("max_output_tokens"); v.Exists() {
		out = mustSet(out, "max_output_tokens", v.Int())
	}
	if v := req.Get("model"); v.Exists() {
		out = mustSet(out, "model", v.String())
	}
	if v := req.Get("parallel_tool_calls"); v.Exists() {
		out = mustSet(out, "parallel_tool_calls", v.Bool())
	}
	if v := req.Get("previous_response_id"); v.Exists() {
		out = mustSet(out, "previous_response_id", v.String())
	}
	if v := req.Get("reasoning"); v.Exists() {
		out = mustSet(out, "reasoning", v.Value())
	}
	if v := req.Get("temperature"); v.Exists() {
		out = mustSet(out, "temperature", v.Float())
	}
	if v := req.Get("tool_choice"); v.Exists() {
		out = mustSet(out, "tool_choice", v.Value())
	}
	if v := req.Get("tools"); v.Exists() {
		out = mustSet(out, "tools", v.Value())
	}
	if v := req.Get("top_p"); v.Exists() {
		out = mustSet(out, "top_p", v.Float())
	}
	if v := req.Get("metadata"); v.Exists() {
		out = mustSet(out, "metadata", v.Value())
	}
	return out
}

// arrangeResponsesOutputs 按 reasoning → message → tool_calls 的顺序组装 output。
func arrangeResponsesOutputs(outputs []interface{}, responseID, reasoning, text string) []interface{} {
	outputIndex := 0
	currentMsgID := fmt.Sprintf("msg_%s_0", responseID)
	if reasoning != "" {
		r := map[string]interface{}{
			"id":     fmt.Sprintf("rs_%s_0", responseID),
			"type":   "reasoning",
			"status": "completed",
			"summary": []interface{}{map[string]interface{}{
				"type": "summary_text",
				"text": reasoning,
			}},
			"content": []interface{}{map[string]interface{}{"type": "reasoning_text", "text": reasoning}},
		}
		outputs = append([]interface{}{r}, outputs...)
		outputIndex = 1
		currentMsgID = fmt.Sprintf("msg_%s_%d", responseID, outputIndex)
	}
	if text != "" {
		m := map[string]interface{}{
			"id":     currentMsgID,
			"type":   "message",
			"status": "completed",
			"content": []interface{}{map[string]interface{}{
				"type":        "output_text",
				"annotations": []interface{}{},
				"logprobs":    []interface{}{},
				"text":        text,
			}},
			"role": "assistant",
		}
		if outputIndex > 0 {
			newOutputs := make([]interface{}, 0, len(outputs)+1)
			newOutputs = append(newOutputs, outputs[0]) // reasoning
			newOutputs = append(newOutputs, m)          // message
			newOutputs = append(newOutputs, outputs[1:]...)
			outputs = newOutputs
		} else {
			outputs = append([]interface{}{m}, outputs...)
		}
	}
	return outputs
}

// writeChatUsageToResponses 把 OpenAI/Claude/Gemini 任一格式的 usage 换算成 Responses usage。
// reasoningLen 是本地累积的 reasoning 字节数，仅在上游未给 reasoning 明细时用于估算。
func writeChatUsageToResponses(out string, usage gjson.Result, reasoningLen int) string {
	var inputTokens, outputTokens, totalTokens, cachedTokens int64
	var cacheCreation, cacheCreation5m, cacheCreation1h int64
	var cacheTTL string

	// OpenAI 格式
	var openaiPromptTokens, openaiCachedTokens int64
	if v := usage.Get("prompt_tokens"); v.Exists() {
		openaiPromptTokens = v.Int()
	}
	if v := usage.Get("completion_tokens"); v.Exists() {
		outputTokens = v.Int()
	}
	if v := usage.Get("total_tokens"); v.Exists() {
		totalTokens = v.Int()
	}
	if v := usage.Get("prompt_tokens_details.cached_tokens"); v.Exists() {
		openaiCachedTokens = v.Int()
	}
	// OpenAI 的 prompt_tokens 包含缓存，扣减口径收敛在 tokenusage.UncachedInputTokens
	subsetSubtracted := false
	if openaiPromptTokens > 0 {
		inputTokens = int64(tokenusage.UncachedInputTokens(int(openaiPromptTokens), int(openaiCachedTokens)))
		cachedTokens = openaiCachedTokens
		subsetSubtracted = openaiCachedTokens > 0
	}
	reasoningTokensFromUsage := usage.Get("completion_tokens_details.reasoning_tokens").Int()

	// Claude 格式（优先级高于 OpenAI），但 input_tokens 不能无条件覆盖上面减好的值：
	// 少数兼容网关两套字段一起发（prompt_tokens 与 cached_tokens 之外还有 input_tokens），
	// 此时 input_tokens 与 prompt_tokens 是同一个含缓存总量，覆盖回去等于作废减法，
	// 客户端再按契约求和 input_tokens + cache_read 就又双计了。
	// 只有 subset 式减法没生效时（上游是纯 Anthropic 语义，input_tokens 本就是 uncached）
	// 才采用 input_tokens。
	if v := usage.Get("input_tokens"); v.Exists() && !subsetSubtracted {
		inputTokens = v.Int()
	}
	if v := usage.Get("output_tokens"); v.Exists() {
		outputTokens = v.Int()
	}
	if v := usage.Get("cache_read_input_tokens"); v.Exists() {
		cachedTokens = v.Int()
	}
	if v := usage.Get("cache_creation_input_tokens"); v.Exists() {
		cacheCreation = v.Int()
	}
	if v := usage.Get("cache_creation_5m_input_tokens"); v.Exists() {
		cacheCreation5m = v.Int()
	}
	if v := usage.Get("cache_creation_1h_input_tokens"); v.Exists() {
		cacheCreation1h = v.Int()
	}

	// 设置缓存 TTL 标识
	cacheTTL = tokenusage.ClaudeCacheTTL(int(cacheCreation5m), int(cacheCreation1h))

	// Gemini 格式（自动去重）
	if v := usage.Get("promptTokenCount"); v.Exists() {
		promptTokens := v.Int()
		geminiCached := usage.Get("cachedContentTokenCount").Int()
		// Gemini 的 promptTokenCount 已包含 cachedContentTokenCount，扣减口径
		// 收敛在 tokenusage.UncachedInputTokens
		inputTokens = int64(tokenusage.UncachedInputTokens(int(promptTokens), int(geminiCached)))
		cachedTokens = geminiCached
	}
	geminiThoughts := usage.Get("thoughtsTokenCount").Int()
	if geminiThoughts > 0 {
		// 已计入 output_tokens；作为上游显式 reasoning 明细，优先于本地字符估算
		// （与 parseGeminiUsage、流式路径同口径）。
		reasoningTokensFromUsage = geminiThoughts
	}
	if v := usage.Get("candidatesTokenCount"); v.Exists() {
		// candidatesTokenCount 不含 thoughtsTokenCount，合并口径收敛在
		// tokenusage.GeminiOutputTokens；Responses 语义下 output_tokens 含 reasoning，
		// 不加就把 thinking 模型的输出系统性低报。
		outputTokens = int64(tokenusage.GeminiOutputTokens(int(v.Int()), int(geminiThoughts)))
	}

	// 计算总量
	if totalTokens == 0 {
		totalTokens = inputTokens + outputTokens
	}

	// 写入基础字段
	out = mustSet(out, "usage.input_tokens", inputTokens)
	out = mustSet(out, "usage.output_tokens", outputTokens)
	out = mustSet(out, "usage.total_tokens", totalTokens)

	// input_tokens_details
	if cachedTokens > 0 {
		out = mustSet(out, "usage.input_tokens_details.cached_tokens", cachedTokens)
	}

	// output_tokens_details
	reasoningTokens := reasoningTokensFromUsage
	if reasoningTokens == 0 && reasoningLen > 0 {
		reasoningTokens = int64(reasoningLen / 4)
	}
	if reasoningTokens > 0 {
		out = mustSet(out, "usage.output_tokens_details.reasoning_tokens", reasoningTokens)
	}

	// Claude 缓存 TTL 细分字段
	if cacheCreation > 0 {
		out = mustSet(out, "usage.cache_creation_input_tokens", cacheCreation)
	}
	if cacheCreation5m > 0 {
		out = mustSet(out, "usage.cache_creation_5m_input_tokens", cacheCreation5m)
	}
	if cacheCreation1h > 0 {
		out = mustSet(out, "usage.cache_creation_1h_input_tokens", cacheCreation1h)
	}
	if cachedTokens > 0 {
		out = mustSet(out, "usage.cache_read_input_tokens", cachedTokens)
	}
	if cacheTTL != "" {
		out = mustSet(out, "usage.cache_ttl", cacheTTL)
	}
	return out
}

// mustSet 写入常量路径；sjson 只在路径非法或值无法编码时报错，属于编码缺陷，直接 panic。
func mustSet(json, path string, value interface{}) string {
	out, err := sjson.Set(json, path, value)
	if err != nil {
		panic(fmt.Sprintf("sjson.Set %q: %v", path, err))
	}
	return out
}

// mustSetRaw 写入常量路径的原始 JSON；失败属于编码缺陷，直接 panic。
func mustSetRaw(json, path, value string) string {
	out, err := sjson.SetRaw(json, path, value)
	if err != nil {
		panic(fmt.Sprintf("sjson.SetRaw %q: %v", path, err))
	}
	return out
}

// mustDelete 删除常量路径；失败属于编码缺陷，直接 panic。
func mustDelete(json, path string) string {
	out, err := sjson.Delete(json, path)
	if err != nil {
		panic(fmt.Sprintf("sjson.Delete %q: %v", path, err))
	}
	return out
}
