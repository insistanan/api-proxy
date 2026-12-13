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

var (
	ephemeralCacheControlRaw = []byte(`{"type":"ephemeral"}`)
	cacheControlNeedle       = []byte("cache_control")
	unicodeEscapeNeedle      = []byte(`\u`)
)

// InjectionStats 记录断点注入的结果与详情。
type InjectionStats struct {
	ExistingCount        int
	InjectedCount        int
	InjectedTools        bool
	InjectedSystem       bool
	InjectedLatestMsg    bool
	InjectedPriorUserMsg bool
}

// buildEphemeralTextBlockArrayRaw 直接拼装单元素文本块数组，复用原始 JSON 字符串字面量，
// 避免经 map/slice 走反射 JSON 编码。
func buildEphemeralTextBlockArrayRaw(rawTextLiteral string) []byte {
	const prefix = `[{"type":"text","text":`
	const suffix = `,"cache_control":{"type":"ephemeral"}}]`
	out := make([]byte, 0, len(prefix)+len(rawTextLiteral)+len(suffix))
	out = append(out, prefix...)
	out = append(out, rawTextLiteral...)
	out = append(out, suffix...)
	return out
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
	editor, err := codec.ParseRawObject(requestBodyBytes)
	if err != nil {
		return requestBodyBytes, false, stats
	}

	toolsVal, _ := editor.Get("tools")
	systemVal, _ := editor.Get("system")
	messagesVal, _ := editor.Get("messages")

	if bytes.Contains(requestBodyBytes, cacheControlNeedle) || bytes.Contains(requestBodyBytes, unicodeEscapeNeedle) {
		stats.ExistingCount = countExistingBreakpointsGJSON(toolsVal, systemVal, messagesVal)
		if stats.ExistingCount >= MaxCacheBreakpoints {
			return requestBodyBytes, false, stats
		}
	}

	budget := MaxCacheBreakpoints - stats.ExistingCount

	if budget > 0 {
		if updated, ok := injectToolsBreakpointRaw(toolsVal); ok {
			editor.SetRaw("tools", updated)
			budget--
			stats.InjectedCount++
			stats.InjectedTools = true
		}
	}
	if budget > 0 {
		if updated, ok := injectSystemBreakpointRaw(systemVal); ok {
			editor.SetRaw("system", updated)
			budget--
			stats.InjectedCount++
			stats.InjectedSystem = true
		}
	}

	var msgOverrides map[int][]byte
	injectedLatestIdx := -1
	var msgElems []gjson.Result
	if budget > 0 && messagesVal.IsArray() {
		msgElems = messagesVal.Array()
		for i := len(msgElems) - 1; i >= 0; i-- {
			if updated, ok := injectMessageBreakpointRaw(msgElems[i]); ok {
				msgOverrides = make(map[int][]byte, 2)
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
						if msgOverrides == nil {
							msgOverrides = make(map[int][]byte, 1)
						}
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
		editor.SetRaw("messages", rebuildArrayRaw(msgElems, msgOverrides))
	}

	if !editor.Modified() {
		return requestBodyBytes, false, stats
	}

	return editor.Bytes(), true, stats
}

func countExistingBreakpointsGJSON(toolsVal, systemVal, messagesVal gjson.Result) int {
	count := 0
	countBlocks := func(blocks gjson.Result) {
		if blocks.IsArray() {
			blocks.ForEach(func(_, block gjson.Result) bool {
				if block.IsObject() && block.Get("cache_control").Exists() {
					count++
				}
				return true
			})
		}
	}
	countBlocks(toolsVal)
	countBlocks(systemVal)
	if messagesVal.IsArray() {
		messagesVal.ForEach(func(_, msg gjson.Result) bool {
			if msg.IsObject() {
				countBlocks(msg.Get("content"))
			}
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
		return buildEphemeralTextBlockArrayRaw(systemVal.Raw), true
	}
	return injectToolsBreakpointRaw(systemVal)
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
		blocks := buildEphemeralTextBlockArrayRaw(content.Raw)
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
