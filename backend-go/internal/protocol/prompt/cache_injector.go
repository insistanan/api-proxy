package prompt

import (
	"bytes"
	"strconv"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"insistanan/api-proxy/internal/protocol/codec"
)

// MaxCacheBreakpoints 是 Anthropic / Bedrock Prompt Caching 允许的最大断点数。
const MaxCacheBreakpoints = 4

var ephemeralCacheControlRaw = []byte(`{"type":"ephemeral"}`)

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
	if len(requestBodyBytes) == 0 || !gjson.ValidBytes(requestBodyBytes) {
		return requestBodyBytes, false, stats
	}
	root := gjson.ParseBytes(requestBodyBytes)
	if !root.IsObject() {
		return requestBodyBytes, false, stats
	}

	toolsVal := lastTopLevelField(root, "tools")
	systemVal := lastTopLevelField(root, "system")
	messagesVal := lastTopLevelField(root, "messages")

	stats.ExistingCount = countExistingBreakpointsGJSON(toolsVal, systemVal, messagesVal)
	if stats.ExistingCount >= MaxCacheBreakpoints {
		return requestBodyBytes, false, stats
	}

	budget := MaxCacheBreakpoints - stats.ExistingCount
	overrides := make(map[string][]byte, 3)

	if budget > 0 {
		if updated, ok := injectToolsBreakpointRaw(toolsVal); ok {
			overrides["tools"] = updated
			budget--
			stats.InjectedCount++
			stats.InjectedTools = true
		}
	}
	if budget > 0 {
		if updated, ok := injectSystemBreakpointRaw(systemVal); ok {
			overrides["system"] = updated
			budget--
			stats.InjectedCount++
			stats.InjectedSystem = true
		}
	}

	msgOverrides := make(map[int][]byte, 2)
	injectedLatestIdx := -1
	var msgElems []gjson.Result
	if budget > 0 && messagesVal.IsArray() {
		msgElems = messagesVal.Array()
		for i := len(msgElems) - 1; i >= 0; i-- {
			if updated, ok := injectMessageBreakpointRaw(msgElems[i]); ok {
				msgOverrides[i] = updated
				injectedLatestIdx = i
				budget--
				stats.InjectedCount++
				stats.InjectedLatestMsg = true
				break
			}
		}
	}
	if budget > 0 && len(msgElems) >= 4 {
		userCount := 0
		for i := len(msgElems) - 1; i >= 0; i-- {
			if !msgElems[i].IsObject() || msgElems[i].Get("role").Str != "user" {
				continue
			}
			userCount++
			if userCount == 2 {
				if i != injectedLatestIdx {
					if updated, ok := injectMessageBreakpointRaw(msgElems[i]); ok {
						msgOverrides[i] = updated
						stats.InjectedCount++
						stats.InjectedPriorUserMsg = true
					}
				}
				break
			}
		}
	}
	if len(msgOverrides) > 0 {
		overrides["messages"] = rebuildArrayRaw(msgElems, msgOverrides)
	}

	if len(overrides) == 0 {
		return requestBodyBytes, false, stats
	}

	return rebuildObjectRaw(root, overrides, len(requestBodyBytes)+256), true, stats
}

func lastTopLevelField(root gjson.Result, target string) gjson.Result {
	var found gjson.Result
	root.ForEach(func(key, value gjson.Result) bool {
		if key.String() == target {
			found = value
		}
		return true
	})
	return found
}

func countExistingBreakpointsGJSON(toolsVal, systemVal, messagesVal gjson.Result) int {
	count := 0
	if toolsVal.IsArray() {
		toolsVal.ForEach(func(_, block gjson.Result) bool {
			if block.IsObject() && block.Get("cache_control").Exists() {
				count++
			}
			return true
		})
	}
	if systemVal.IsArray() {
		systemVal.ForEach(func(_, block gjson.Result) bool {
			if block.IsObject() && block.Get("cache_control").Exists() {
				count++
			}
			return true
		})
	}
	if messagesVal.IsArray() {
		messagesVal.ForEach(func(_, msg gjson.Result) bool {
			if !msg.IsObject() {
				return true
			}
			content := msg.Get("content")
			if !content.IsArray() {
				return true
			}
			content.ForEach(func(_, block gjson.Result) bool {
				if block.IsObject() && block.Get("cache_control").Exists() {
					count++
				}
				return true
			})
			return true
		})
	}
	return count
}

func injectToolsBreakpointRaw(toolsVal gjson.Result) ([]byte, bool) {
	if !toolsVal.IsArray() {
		return nil, false
	}
	elems := toolsVal.Array()
	if len(elems) == 0 {
		return nil, false
	}
	last := elems[len(elems)-1]
	if !last.IsObject() || last.Get("cache_control").Exists() {
		return nil, false
	}
	updated, err := sjson.SetRawBytes([]byte(last.Raw), "cache_control", ephemeralCacheControlRaw)
	if err != nil {
		return nil, false
	}
	return rebuildArrayRaw(elems, map[int][]byte{len(elems) - 1: updated}), true
}

func injectSystemBreakpointRaw(systemVal gjson.Result) ([]byte, bool) {
	if !systemVal.Exists() {
		return nil, false
	}
	if systemVal.Type == gjson.String {
		if systemVal.Str == "" {
			return nil, false
		}
		encoded, err := codec.MarshalJSONNoEscape([]interface{}{
			map[string]interface{}{
				"type":          "text",
				"text":          systemVal.Str,
				"cache_control": makeCacheControl(),
			},
		})
		if err != nil {
			return nil, false
		}
		return encoded, true
	}
	if !systemVal.IsArray() {
		return nil, false
	}
	elems := systemVal.Array()
	if len(elems) == 0 {
		return nil, false
	}
	last := elems[len(elems)-1]
	if !last.IsObject() || last.Get("cache_control").Exists() {
		return nil, false
	}
	updated, err := sjson.SetRawBytes([]byte(last.Raw), "cache_control", ephemeralCacheControlRaw)
	if err != nil {
		return nil, false
	}
	return rebuildArrayRaw(elems, map[int][]byte{len(elems) - 1: updated}), true
}

func injectMessageBreakpointRaw(msg gjson.Result) ([]byte, bool) {
	if !msg.IsObject() {
		return nil, false
	}
	content := msg.Get("content")
	if !content.Exists() {
		return nil, false
	}
	if content.Type == gjson.String {
		blocks, err := codec.MarshalJSONNoEscape([]interface{}{
			map[string]interface{}{
				"type":          "text",
				"text":          content.Str,
				"cache_control": makeCacheControl(),
			},
		})
		if err != nil {
			return nil, false
		}
		updated, err := sjson.SetRawBytes([]byte(msg.Raw), "content", blocks)
		if err != nil {
			return nil, false
		}
		return updated, true
	}
	if !content.IsArray() {
		return nil, false
	}
	blocks := content.Array()
	if len(blocks) == 0 {
		return nil, false
	}
	for i := len(blocks) - 1; i >= 0; i-- {
		block := blocks[i]
		if !block.IsObject() {
			continue
		}
		blockType := block.Get("type").Str
		if blockType == "thinking" || blockType == "redacted_thinking" {
			continue
		}
		if block.Get("cache_control").Exists() {
			return nil, false
		}
		updated, err := sjson.SetRawBytes([]byte(msg.Raw), "content."+strconv.Itoa(i)+".cache_control", ephemeralCacheControlRaw)
		if err != nil {
			return nil, false
		}
		return updated, true
	}
	return nil, false
}

func rebuildArrayRaw(elems []gjson.Result, overrides map[int][]byte) []byte {
	size := 2 + len(elems)
	for i, el := range elems {
		if rep, ok := overrides[i]; ok {
			size += len(rep)
		} else {
			size += len(el.Raw)
		}
	}
	var buf bytes.Buffer
	buf.Grow(size)
	buf.WriteByte('[')
	for i, el := range elems {
		if i > 0 {
			buf.WriteByte(',')
		}
		if rep, ok := overrides[i]; ok {
			buf.Write(rep)
		} else {
			buf.WriteString(el.Raw)
		}
	}
	buf.WriteByte(']')
	return buf.Bytes()
}

func rebuildObjectRaw(root gjson.Result, overrides map[string][]byte, estimatedSize int) []byte {
	type rawField struct {
		key    string
		rawKey string
		raw    string
	}
	order := make([]rawField, 0, 16)
	indexByKey := make(map[string]int, 16)
	root.ForEach(func(key, value gjson.Result) bool {
		k := key.String()
		if idx, exists := indexByKey[k]; exists {
			order[idx].raw = value.Raw
		} else {
			indexByKey[k] = len(order)
			order = append(order, rawField{key: k, rawKey: key.Raw, raw: value.Raw})
		}
		return true
	})

	var buf bytes.Buffer
	buf.Grow(estimatedSize)
	buf.WriteByte('{')
	for i, field := range order {
		if i > 0 {
			buf.WriteByte(',')
		}
		// 字段均来自已验证的 JSON 对象，直接保留原始键及其转义。
		buf.WriteString(field.rawKey)
		buf.WriteByte(':')
		if rep, ok := overrides[field.key]; ok {
			buf.Write(rep)
		} else {
			buf.WriteString(field.raw)
		}
	}
	buf.WriteByte('}')
	return buf.Bytes()
}
