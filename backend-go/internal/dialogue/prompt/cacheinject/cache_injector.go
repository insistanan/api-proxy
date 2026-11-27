package cacheinject

import (
	"insistanan/api-proxy/internal/protocol/codec"
)

// MaxCacheBreakpoints 是 Anthropic / Bedrock Prompt Caching 允许的最大断点数。
const MaxCacheBreakpoints = 4

// InjectionStats 记录断点注入的结果与详情。
type InjectionStats struct {
	ExistingCount        int
	InjectedCount        int
	InjectedTools        bool
	InjectedSystem       bool
	InjectedLatestMsg    bool
	InjectedPriorUserMsg bool
}

func makeCacheControl() map[string]string {
	return map[string]string{"type": "ephemeral"}
}

// CountExistingBreakpoints 计算请求体中已有的 cache_control 断点总数。
func CountExistingBreakpoints(payload map[string]interface{}) int {
	count := 0
	if tools, ok := codec.SliceField(payload, "tools"); ok {
		count += countCacheControlBlocks(tools)
	}
	if system, ok := codec.SliceField(payload, "system"); ok {
		count += countCacheControlBlocks(system)
	}
	if messages, ok := codec.SliceField(payload, "messages"); ok {
		count += countMessageBreakpoints(messages)
	}
	return count
}

func countCacheControlBlocks(blocks []interface{}) int {
	count := 0
	for _, rawBlock := range blocks {
		block, ok := codec.AsMap(rawBlock)
		if !ok {
			continue
		}
		if _, has := block["cache_control"]; has {
			count++
		}
	}
	return count
}

func countMessageBreakpoints(messages []interface{}) int {
	count := 0
	for _, rawMessage := range messages {
		message, ok := codec.AsMap(rawMessage)
		if !ok {
			continue
		}
		blocks, ok := codec.SliceField(message, "content")
		if !ok {
			continue
		}
		count += countCacheControlBlocks(blocks)
	}
	return count
}

// InjectPromptCacheBreakpoints 在请求体关键位置智能注入 cache_control: {"type": "ephemeral"} 断点：
// 1. tools 末尾（稳定工具集定义）
// 2. system 末尾（稳定系统提示词）
// 3. 最后一条可缓存消息（user/tool_result/assistant）的最后一个非 thinking block
// 4. 倒数第二条 user 消息（覆盖长工具轮次中的历史前缀）
//
// 若请求体已有断点 >= 4 则原样返回，保留调用方自主设定的断点。
func InjectPromptCacheBreakpoints(requestBodyBytes []byte) ([]byte, bool, InjectionStats) {
	var stats InjectionStats
	if len(requestBodyBytes) == 0 {
		return requestBodyBytes, false, stats
	}

	payload, ok := codec.DecodeJSONObject(requestBodyBytes)
	if !ok {
		return requestBodyBytes, false, stats
	}

	stats.ExistingCount = CountExistingBreakpoints(payload)
	if stats.ExistingCount >= MaxCacheBreakpoints {
		return requestBodyBytes, false, stats
	}

	budget := MaxCacheBreakpoints - stats.ExistingCount
	modified := false

	if budget > 0 && injectToolsBreakpoint(payload) {
		budget--
		stats.InjectedCount++
		stats.InjectedTools = true
		modified = true
	}
	if budget > 0 && injectSystemBreakpoint(payload) {
		budget--
		stats.InjectedCount++
		stats.InjectedSystem = true
		modified = true
	}
	if budget > 0 && injectLatestMessageBreakpoint(payload) {
		budget--
		stats.InjectedCount++
		stats.InjectedLatestMsg = true
		modified = true
	}
	if budget > 0 && injectPriorUserMessageBreakpoint(payload) {
		stats.InjectedCount++
		stats.InjectedPriorUserMsg = true
		modified = true
	}

	if !modified {
		return requestBodyBytes, false, stats
	}

	modifiedBytes, err := codec.MarshalJSONNoEscape(payload)
	if err != nil {
		return requestBodyBytes, false, stats
	}
	return modifiedBytes, true, stats
}

// injectToolsBreakpoint 在 tools 末尾注入断点；返回是否实际注入。
func injectToolsBreakpoint(payload map[string]interface{}) bool {
	tools, ok := codec.SliceField(payload, "tools")
	if !ok || len(tools) == 0 {
		return false
	}
	tool, ok := codec.AsMap(tools[len(tools)-1])
	if !ok {
		return false
	}
	if _, has := tool["cache_control"]; has {
		return false
	}
	tool["cache_control"] = makeCacheControl()
	return true
}

// injectSystemBreakpoint 在 system 末尾注入断点；字符串会包装为 text block。
func injectSystemBreakpoint(payload map[string]interface{}) bool {
	rawSystem, exists := payload["system"]
	if !exists {
		return false
	}
	if system, isString := codec.AsString(rawSystem); isString {
		if system == "" {
			return false
		}
		payload["system"] = []interface{}{
			map[string]interface{}{
				"type":          "text",
				"text":          system,
				"cache_control": makeCacheControl(),
			},
		}
		return true
	}
	system, ok := codec.AsSlice(rawSystem)
	if !ok || len(system) == 0 {
		return false
	}
	block, ok := codec.AsMap(system[len(system)-1])
	if !ok {
		return false
	}
	if _, has := block["cache_control"]; has {
		return false
	}
	block["cache_control"] = makeCacheControl()
	return true
}

// injectLatestMessageBreakpoint 在最后一条可缓存消息上注入断点。
func injectLatestMessageBreakpoint(payload map[string]interface{}) bool {
	messages, ok := codec.SliceField(payload, "messages")
	if !ok {
		return false
	}
	for i := len(messages) - 1; i >= 0; i-- {
		message, ok := codec.AsMap(messages[i])
		if !ok {
			continue
		}
		if injectMessageBreakpoint(message) {
			return true
		}
	}
	return false
}

// injectPriorUserMessageBreakpoint 在倒数第二条 user 消息上注入断点，
// 覆盖长工具轮次中的历史前缀。
func injectPriorUserMessageBreakpoint(payload map[string]interface{}) bool {
	messages, ok := codec.SliceField(payload, "messages")
	if !ok || len(messages) < 4 {
		return false
	}
	userCount := 0
	for i := len(messages) - 1; i >= 0; i-- {
		message, ok := codec.AsMap(messages[i])
		if !ok {
			continue
		}
		role, _ := codec.StringField(message, "role")
		if role != "user" {
			continue
		}
		userCount++
		if userCount == 2 {
			return injectMessageBreakpoint(message)
		}
	}
	return false
}

func injectMessageBreakpoint(msgMap map[string]interface{}) bool {
	rawContent, hasContent := msgMap["content"]
	if !hasContent {
		return false
	}

	// 字符串 content 转换为 block array
	if text, isString := codec.AsString(rawContent); isString {
		msgMap["content"] = []interface{}{
			map[string]interface{}{
				"type":          "text",
				"text":          text,
				"cache_control": makeCacheControl(),
			},
		}
		return true
	}

	blocks, ok := codec.AsSlice(rawContent)
	if !ok || len(blocks) == 0 {
		return false
	}

	// 倒序寻找第一个非 thinking / redacted_thinking 块
	for i := len(blocks) - 1; i >= 0; i-- {
		block, ok := codec.AsMap(blocks[i])
		if !ok {
			continue
		}
		blockType, _ := codec.StringField(block, "type")
		if blockType == "thinking" || blockType == "redacted_thinking" {
			continue
		}
		if _, has := block["cache_control"]; has {
			return false
		}
		block["cache_control"] = makeCacheControl()
		return true
	}
	return false
}
