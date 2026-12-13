package pipeline

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/sensitive"
)

type streamSafetyBoundary struct {
	terminal     bool
	branches     []string
	stoppedTools []string
}

// 每个 SSE 事件只解析一次结束边界，避免扫描与还原重复解析整段 JSON。
type safetyEvent struct {
	boundary streamSafetyBoundary
	values   []any
}

func parseSafetyEvent(event string, inspect func(int, map[string]any) error) (safetyEvent, error) {
	var parsed safetyEvent
	lineIndex := -1
	for line := range strings.SplitSeq(event, "\n") {
		lineIndex++
		payload, ok := codec.ParseSSEDataLine(line)
		if !ok {
			continue
		}
		var value any
		switch payload {
		case codec.SSEDoneMarker:
			parsed.boundary.terminal = true
		case "":
		default:
			decoder := json.NewDecoder(strings.NewReader(payload))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				return safetyEvent{}, wrapContentSafetyHookError(fmt.Errorf("解析待检查 SSE 数据失败: %w", err))
			}
			if _, err := decoder.Token(); err != io.EOF {
				return safetyEvent{}, wrapContentSafetyHookError(fmt.Errorf("SSE 数据包含无效尾部"))
			}
			if data, ok := value.(map[string]any); ok {
				if inspect != nil {
					if err := inspect(lineIndex, data); err != nil {
						return safetyEvent{}, err
					}
				}
				parsed.boundary.observe(data)
			}
		}
		parsed.values = append(parsed.values, value)
	}
	return parsed, nil
}

func (boundary *streamSafetyBoundary) observe(data map[string]any) {
	switch data["type"] {
	case "message_stop", "response.completed", "response.incomplete":
		boundary.terminal = true
	case "content_block_stop":
		boundary.stoppedTools = append(boundary.stoppedTools, "messages.content_block."+strings.TrimSpace(fmt.Sprint(data["index"])))
	case "response.output_item.done":
		item, _ := data["item"].(map[string]interface{})
		if item["type"] == "function_call" || item["type"] == "custom_tool_call" || item["type"] == "tool_search_call" {
			for _, field := range []string{"output_index", "item_id", "call_id"} {
				if value, exists := data[field]; exists {
					boundary.stoppedTools = append(boundary.stoppedTools, "responses.tool."+strings.TrimSpace(fmt.Sprint(value)))
					break
				}
			}
		}
	}
	// 只结束声明 finish 的候选，其他候选可能仍在接收半段参数。
	for _, field := range []string{"choices", "candidates"} {
		items, _ := data[field].([]any)
		finishField := "finish_reason"
		if field == "candidates" {
			finishField = "finishReason"
		}
		for index, value := range items {
			item, _ := value.(map[string]any)
			if reason, ok := item[finishField].(string); ok && reason != "" {
				boundary.branches = append(boundary.branches, streamBranchKey(field, item["index"], index))
			}
		}
	}
}

func streamBranchKey(field string, index any, fallback int) string {
	var part string
	switch v := index.(type) {
	case nil:
	case json.Number:
		part = strings.TrimSpace(v.String())
	case int:
		part = strconv.Itoa(v)
	case int64:
		part = strconv.FormatInt(v, 10)
	case string:
		part = strings.TrimSpace(v)
	default:
		part = strings.TrimSpace(fmt.Sprint(v))
	}
	if part == "" {
		part = strconv.Itoa(fallback)
	}
	if field == "choices" {
		return "chat.choice." + part + "."
	}
	if field == "candidates" {
		return "gemini.candidate." + part + "."
	}
	return ""
}

// tryFastInspectSSEEvent 在 inspect == nil 且无工具审核/暂存队列的常见路径下，
// 用 gjson 零反射完成 JSON 合法性检查、流边界判定和常见纯文本增量还原状态更新。
// 遇到任意复杂结构、边界事件、待还原占位符、工具参数或畸形 JSON 时返回 handled=false，
// 交由完整的 parseSafetyEvent + restoreAttachedSSEEvent 路径处理，确保语义完全一致。
func tryFastInspectSSEEvent(attached *attachedHookPipeline, event string) (string, bool, error) {
	if event == "" {
		return "", true, nil
	}
	var (
		eventName    string
		hasEventName bool
		payload      string
		dataCount    int
	)
	for rem := event; ; {
		var line string
		if nl := strings.IndexByte(rem, '\n'); nl >= 0 {
			line = rem[:nl]
			rem = rem[nl+1:]
		} else {
			line = rem
			rem = ""
		}
		if !hasEventName && strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(line[len("event:"):])
			hasEventName = true
		} else if p, ok := codec.ParseSSEDataLine(line); ok {
			dataCount++
			if dataCount > 1 {
				return "", false, nil
			}
			payload = p
		}
		if rem == "" {
			break
		}
	}
	if dataCount == 0 || payload == "" {
		attached.streamMu.Lock()
		noTools := len(attached.toolArgs) == 0 && len(attached.toolDelivery) == 0
		attached.streamMu.Unlock()
		if noTools {
			return event, true, nil
		}
		return "", false, nil
	}
	if payload == codec.SSEDoneMarker {
		return "", false, nil
	}
	trimmed := strings.TrimLeft(payload, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '{' || !gjson.Valid(payload) {
		return "", false, nil
	}

	attached.streamMu.Lock()
	if len(attached.toolArgs) > 0 || len(attached.toolDelivery) > 0 {
		attached.streamMu.Unlock()
		return "", false, nil
	}
	canRestore := attached.vault != nil && attached.vault.CanRestore()
	if canRestore {
		if err := attached.vault.Err(); err != nil {
			attached.streamMu.Unlock()
			return "", true, wrapContentSafetyHookError(err)
		}
		if len(attached.restorePending) > 0 {
			attached.streamMu.Unlock()
			return "", false, nil
		}
	}
	root := gjson.Parse(payload)
	if !canRestore {
		hasBoundary := hasStreamBoundaryGJSON(root)
		attached.streamMu.Unlock()
		if !hasBoundary {
			return event, true, nil
		}
		return "", false, nil
	}
	handled := tryFastTouchPlainDeltaGJSON(attached, eventName, root)
	attached.streamMu.Unlock()
	if handled {
		return event, true, nil
	}
	return "", false, nil
}

func hasStreamBoundaryGJSON(root gjson.Result) bool {
	hasBoundary := false
	root.ForEach(func(k, v gjson.Result) bool {
		switch k.Str {
		case "type":
			switch v.Str {
			case "message_stop", "response.completed", "response.incomplete", "content_block_stop", "response.output_item.done":
				hasBoundary = true
				return false
			}
		case "choices":
			if v.IsArray() {
				v.ForEach(func(_, item gjson.Result) bool {
					if fr := item.Get("finish_reason"); fr.Type == gjson.String && fr.Str != "" {
						hasBoundary = true
						return false
					}
					return true
				})
				if hasBoundary {
					return false
				}
			}
		case "candidates":
			if v.IsArray() {
				v.ForEach(func(_, item gjson.Result) bool {
					if fr := item.Get("finishReason"); fr.Type == gjson.String && fr.Str != "" {
						hasBoundary = true
						return false
					}
					return true
				})
				if hasBoundary {
					return false
				}
			}
		}
		return true
	})
	return hasBoundary
}

func isSignedStreamType(t string) bool {
	return t == "thinking" || t == "thinking_delta" || t == "redacted_thinking" ||
		t == "compaction" || t == "compaction_summary" || t == "compaction_delta"
}

func isFastSkippableJSONValue(v gjson.Result) bool {
	switch v.Type {
	case gjson.Number, gjson.True, gjson.False, gjson.Null:
		return true
	case gjson.JSON:
		return v.Raw == "[]" || v.Raw == "{}"
	default:
		return false
	}
}

type fastIdentityPair struct {
	key string
	val string
}

func touchFastRestorer(attached *attachedHookPipeline, keyBytes []byte, text string) bool {
	if attached.restorers != nil {
		if r := attached.restorers[string(keyBytes)]; r != nil {
			if r.Pending() {
				return false
			}
			r.ConsumeUnchanged(text)
			return true
		}
	} else {
		attached.restorers = make(map[string]*sensitive.StreamRestorer, 4)
	}
	r := sensitive.NewStreamRestorer(attached.vault)
	r.ConsumeUnchanged(text)
	attached.restorers[string(keyBytes)] = r
	return true
}

func appendSortedIdentitiesKey(buf []byte, ids []fastIdentityPair) []byte {
	for i := 1; i < len(ids); i++ {
		cur := ids[i]
		j := i - 1
		for j >= 0 && ids[j].key > cur.key {
			ids[j+1] = ids[j]
			j--
		}
		ids[j+1] = cur
	}
	for i, id := range ids {
		if i > 0 {
			buf = append(buf, '|')
		}
		buf = append(buf, '.')
		buf = append(buf, id.key...)
		buf = append(buf, '=')
		buf = append(buf, id.val...)
	}
	return buf
}

// tryFastTouchPlainDeltaGJSON 处理 Responses / Messages / Chat 三种最高频纯文本增量事件。
// 调用方已持有 attached.streamMu 且确认无工具审核状态与待还原前缀。
func tryFastTouchPlainDeltaGJSON(attached *attachedHookPipeline, eventName string, root gjson.Result) bool {
	var (
		eventType  string
		deltaVal   gjson.Result
		hasDelta   bool
		choicesVal gjson.Result
		hasChoices bool
		identities [4]fastIdentityPair
		idCount    int
		ok         = true
	)
	root.ForEach(func(k, v gjson.Result) bool {
		key := k.Str
		switch key {
		case "type":
			if v.Type != gjson.String {
				ok = false
				return false
			}
			eventType = v.Str
			switch eventType {
			case "message_stop", "response.completed", "response.incomplete", "content_block_stop", "response.output_item.done":
				ok = false
				return false
			}
			if isSignedStreamType(eventType) {
				ok = false
				return false
			}
		case "thought":
			if v.Type == gjson.True {
				ok = false
				return false
			}
		case "thoughtSignature", "thought_signature":
			if v.Type != gjson.Null {
				ok = false
				return false
			}
		case "delta":
			if hasDelta {
				ok = false
				return false
			}
			deltaVal = v
			hasDelta = true
		case "choices":
			if hasChoices {
				ok = false
				return false
			}
			choicesVal = v
			hasChoices = true
		case "candidates":
			ok = false
			return false
		default:
			if isStreamIdentityField(key) {
				if v.Type == gjson.Number {
					if idCount >= len(identities) {
						ok = false
						return false
					}
					identities[idCount] = fastIdentityPair{key: key, val: v.Raw}
					idCount++
					return true
				}
			}
			if isStreamStructuralField(key) || isFastSkippableJSONValue(v) {
				return true
			}
			ok = false
			return false
		}
		return true
	})
	if !ok {
		return false
	}

	var keyStack [256]byte
	// 1. Responses 文本/思考增量事件
	if !hasChoices && hasDelta && deltaVal.Type == gjson.String &&
		(eventType == "response.output_text.delta" || eventType == "response.reasoning_text.delta" || eventType == "response.reasoning_summary_text.delta") {
		text := deltaVal.String()
		if sensitive.MayStartOrContainMasked(text) {
			return false
		}
		buf := append(keyStack[:0], "line[0]|"...)
		buf = append(buf, eventName...)
		buf = append(buf, "|.delta|"...)
		buf = appendSortedIdentitiesKey(buf, identities[:idCount])
		return touchFastRestorer(attached, buf, text)
	}

	// 2. Anthropic Messages content_block_delta (text_delta)
	if !hasChoices && hasDelta && eventType == "content_block_delta" && deltaVal.IsObject() {
		return tryFastTouchMessagesDelta(attached, eventName, deltaVal, identities[:idCount], keyStack[:0])
	}

	// 3. OpenAI Chat Completions 单候选纯文本增量
	if eventType == "" && !hasDelta && hasChoices && idCount == 0 && choicesVal.IsArray() {
		return tryFastTouchChatDelta(attached, eventName, choicesVal, keyStack[:0])
	}

	return false
}

func tryFastTouchMessagesDelta(attached *attachedHookPipeline, eventName string, deltaVal gjson.Result, identities []fastIdentityPair, keyBuf []byte) bool {
	var (
		deltaType string
		text      string
		hasText   bool
		deltaOK   = true
	)
	deltaVal.ForEach(func(dk, dv gjson.Result) bool {
		key := dk.Str
		switch key {
		case "type":
			if dv.Type != gjson.String {
				deltaOK = false
				return false
			}
			deltaType = dv.Str
		case "text":
			if hasText || dv.Type != gjson.String {
				deltaOK = false
				return false
			}
			text = dv.String()
			hasText = true
		case "thought":
			if dv.Type == gjson.True {
				deltaOK = false
				return false
			}
		case "thoughtSignature", "thought_signature":
			if dv.Type != gjson.Null {
				deltaOK = false
				return false
			}
		default:
			if isStreamIdentityField(key) {
				deltaOK = false
				return false
			}
			if isStreamStructuralField(key) || isFastSkippableJSONValue(dv) {
				return true
			}
			deltaOK = false
			return false
		}
		return true
	})
	if !deltaOK || deltaType != "text_delta" || !hasText || sensitive.MayStartOrContainMasked(text) {
		return false
	}
	buf := append(keyBuf, "line[0]|"...)
	buf = append(buf, eventName...)
	buf = append(buf, "|.delta.text|"...)
	buf = appendSortedIdentitiesKey(buf, identities)
	return touchFastRestorer(attached, buf, text)
}

func tryFastTouchChatDelta(attached *attachedHookPipeline, eventName string, choicesVal gjson.Result, keyBuf []byte) bool {
	var (
		choiceCount    int
		choiceIndex    string
		hasChoiceIndex bool
		text           string
		hasContent     bool
		chatOK         = true
	)
	choicesVal.ForEach(func(_, choice gjson.Result) bool {
		choiceCount++
		if choiceCount > 1 || !choice.IsObject() {
			chatOK = false
			return false
		}
		choice.ForEach(func(ck, cv gjson.Result) bool {
			key := ck.Str
			switch key {
			case "type":
				if isSignedStreamType(cv.Str) {
					chatOK = false
					return false
				}
			case "finish_reason":
				if cv.Type == gjson.String && cv.Str != "" {
					chatOK = false
					return false
				}
				if cv.Type != gjson.Null && cv.Type != gjson.String {
					chatOK = false
					return false
				}
			case "index":
				if cv.Type == gjson.Number {
					choiceIndex = cv.Raw
					hasChoiceIndex = true
				} else if cv.Type != gjson.Null {
					chatOK = false
					return false
				}
			case "thought":
				if cv.Type == gjson.True {
					chatOK = false
					return false
				}
			case "thoughtSignature", "thought_signature":
				if cv.Type != gjson.Null {
					chatOK = false
					return false
				}
			case "delta":
				if !cv.IsObject() {
					chatOK = false
					return false
				}
				text, hasContent, chatOK = scanFastChatDeltaObject(cv, text, hasContent)
				if !chatOK {
					return false
				}
			default:
				if isStreamIdentityField(key) {
					chatOK = false
					return false
				}
				if isStreamStructuralField(key) || isFastSkippableJSONValue(cv) {
					return true
				}
				chatOK = false
				return false
			}
			return true
		})
		return chatOK
	})
	if !chatOK || choiceCount != 1 || !hasContent || sensitive.MayStartOrContainMasked(text) {
		return false
	}
	buf := append(keyBuf, "line[0]|"...)
	buf = append(buf, eventName...)
	if hasChoiceIndex {
		buf = append(buf, "|.choices[index="...)
		buf = append(buf, choiceIndex...)
		buf = append(buf, "].delta.content|.choices[index="...)
		buf = append(buf, choiceIndex...)
		buf = append(buf, "].index="...)
		buf = append(buf, choiceIndex...)
	} else {
		buf = append(buf, "|.choices[0].delta.content|"...)
	}
	return touchFastRestorer(attached, buf, text)
}

func scanFastChatDeltaObject(delta gjson.Result, text string, hasContent bool) (string, bool, bool) {
	chatOK := true
	delta.ForEach(func(dk, dv gjson.Result) bool {
		dkey := dk.Str
		switch dkey {
		case "type":
			if isSignedStreamType(dv.Str) {
				chatOK = false
				return false
			}
		case "content":
			if dv.Type == gjson.String {
				if hasContent {
					chatOK = false
					return false
				}
				text = dv.String()
				hasContent = true
			} else if dv.Type != gjson.Null {
				chatOK = false
				return false
			}
		case "thought":
			if dv.Type == gjson.True {
				chatOK = false
				return false
			}
		case "thoughtSignature", "thought_signature":
			if dv.Type != gjson.Null {
				chatOK = false
				return false
			}
		default:
			if isStreamIdentityField(dkey) {
				chatOK = false
				return false
			}
			if isStreamStructuralField(dkey) || isFastSkippableJSONValue(dv) {
				return true
			}
			chatOK = false
			return false
		}
		return true
	})
	return text, hasContent, chatOK
}
