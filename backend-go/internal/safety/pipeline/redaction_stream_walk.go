package pipeline

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// Replacer 可并发复用，避免每个 SSE 字段都重建替换表。
var streamIdentityFieldNormalizer = strings.NewReplacer("_", "", "-", "")

type streamPathStep struct {
	key   string
	index int
	array bool
}

type streamRestoreTemplate struct {
	value     interface{}
	path      []streamPathStep
	eventName string
}

func restoreStreamValue(attached *attachedHookPipeline, root, value interface{}, key string, path []streamPathStep, identities []string, eventName string, complete bool) bool {
	changed := false
	switch typed := value.(type) {
	case map[string]interface{}:
		business := streamPathIsToolValue(path)
		if !business && sensitive.IsSignedProtocolValue(typed) {
			if call, ok := typed["functionCall"].(map[string]interface{}); ok {
				body, err := codec.MarshalJSONNoEscape(call["args"])
				if err != nil || sensitive.ContainsPlaceholderCandidate(string(body)) {
					attached.restoreErr = fmt.Errorf("签名工具参数包含脱敏占位符，无法安全还原并保持签名")
				}
			}
			return false
		}
		fields := sortedMapKeys(typed)
		if !business {
			identities = appendStreamIdentities(identities, path, typed, fields)
		}
		for _, field := range fields {
			if !business && isStreamStructuralField(field) {
				continue
			}
			childPath := appendPath(path, streamPathStep{key: field})
			// 工具完整快照独立还原；末尾占位符不能留到客户端已开始执行之后才释放。
			childComplete := complete || field == "input" && (typed["type"] == "tool_use" || typed["type"] == "custom_tool_call" || typed["type"] == "tool_search_call" ||
				equalString(rootEventType(root), "response.custom_tool_call_input.done")) ||
				field == "arguments" && (typed["type"] == "function_call" || typed["type"] == "tool_search_call" || equalString(rootEventType(root), "response.function_call_arguments.done")) ||
				field == "args" && typed["name"] != nil && streamPathHasFunction(path)
			if text, ok := typed[field].(string); ok {
				stateKey := streamStateKey(key, eventName, childPath, identities)
				jsonEncoded := !business && (field == "partial_json" || field == "arguments" && (typed["name"] != nil || typed["type"] == "function_call" || typed["type"] == "tool_search_call" ||
					equalString(rootEventType(root), "response.function_call_arguments.done") || streamPathHasFunction(path)) ||
					field == "delta" && equalString(rootEventType(root), "response.function_call_arguments.delta"))
				if childComplete && (business || jsonEncoded) && json.Valid([]byte(text)) && (jsonEncoded || strings.HasPrefix(strings.TrimSpace(text), "{") || strings.HasPrefix(strings.TrimSpace(text), "[")) {
					restored, err := attached.vault.RestoreToolJSON([]byte(text))
					if err != nil {
						attached.restoreErr = err
						return changed
					}
					if string(restored) != text {
						typed[field] = string(restored)
						changed = true
					}
					continue
				}
				var restorer *sensitive.StreamRestorer
				if childComplete {
					restorer = sensitive.NewStreamRestorer(attached.vault)
					if jsonEncoded {
						restorer = sensitive.NewJSONStreamRestorer(attached.vault)
					}
				} else {
					restorer = attached.restorer(stateKey, jsonEncoded)
				}
				restored := restorer.Feed(text)
				if childComplete {
					restored += restorer.Flush()
				}
				if restored != text {
					typed[field] = restored
					changed = true
				}
				if restorer.Pending() {
					attached.restorePending[stateKey] = streamRestoreTemplate{value: root, path: childPath, eventName: eventName}
				} else {
					attached.deleteRestorePending(stateKey)
				}
				continue
			}
			if restoreStreamValue(attached, root, typed[field], key, childPath, identities, eventName, childComplete) {
				changed = true
			}
		}
	case []interface{}:
		for index := range typed {
			childPath := appendPath(path, streamPathStep{index: index, array: true})
			if text, ok := typed[index].(string); ok {
				stateKey := streamStateKey(key, eventName, childPath, identities)
				var restorer *sensitive.StreamRestorer
				if complete {
					restorer = sensitive.NewStreamRestorer(attached.vault)
				} else {
					restorer = attached.restorer(stateKey)
				}
				restored := restorer.Feed(text)
				if complete {
					restored += restorer.Flush()
				}
				if restored != text {
					typed[index] = restored
					changed = true
				}
				if restorer.Pending() {
					attached.restorePending[stateKey] = streamRestoreTemplate{value: root, path: childPath, eventName: eventName}
				} else {
					attached.deleteRestorePending(stateKey)
				}
				continue
			}
			if restoreStreamValue(attached, root, typed[index], key, childPath, identities, eventName, complete) {
				changed = true
			}
		}
	}
	return changed
}

func streamPathIsToolValue(path []streamPathStep) bool {
	for _, step := range path {
		if step.key == "args" || step.key == "input" || step.key == "arguments" {
			return true
		}
	}
	return false
}

func rootEventType(root interface{}) interface{} {
	if data, ok := root.(map[string]interface{}); ok {
		return data["type"]
	}
	return nil
}

func streamPathHasFunction(path []streamPathStep) bool {
	for _, step := range path {
		if step.key == "function" || step.key == "function_call" || step.key == "functionCall" {
			return true
		}
	}
	return false
}

func restoreTemplateMatchesBranch(template streamRestoreTemplate, branches []string) bool {
	root, ok := template.value.(map[string]interface{})
	if !ok || len(template.path) == 0 {
		return false
	}
	var keys []string
	if root["type"] == "content_block_delta" {
		keys = append(keys, "messages.content_block."+strings.TrimSpace(fmt.Sprint(root["index"])))
	}
	if eventType, _ := root["type"].(string); strings.HasPrefix(eventType, "response.") {
		for _, field := range []string{"output_index", "item_id", "call_id"} {
			if identity, exists := root[field]; exists {
				keys = append(keys, "responses.tool."+strings.TrimSpace(fmt.Sprint(identity)))
			}
		}
	}
	if len(template.path) >= 2 && template.path[1].array {
		field := template.path[0].key
		items, array := root[field].([]interface{})
		index := template.path[1].index
		if array && index >= 0 && index < len(items) {
			if item, object := items[index].(map[string]interface{}); object {
				keys = append(keys, streamBranchKey(field, item["index"], index))
			}
		}
	}
	for _, branch := range branches {
		for _, key := range keys {
			if key != "" && branch == key {
				return true
			}
		}
	}
	return false
}

func appendPath(path []streamPathStep, step streamPathStep) []streamPathStep {
	result := make([]streamPathStep, len(path)+1)
	copy(result, path)
	result[len(path)] = step
	return result
}

func streamPathKey(path []streamPathStep) string {
	if len(path) == 0 {
		return ""
	}
	var builder strings.Builder
	var numBuf [24]byte
	for _, step := range path {
		if step.array {
			builder.WriteByte('[')
			builder.Write(strconv.AppendInt(numBuf[:0], int64(step.index), 10))
			builder.WriteByte(']')
		} else {
			builder.WriteByte('.')
			builder.WriteString(step.key)
		}
	}
	return builder.String()
}

func streamStateKey(lineKey, eventName string, path []streamPathStep, identities []string) string {
	logicalPath := streamPathKey(path)
	if len(identities) == 0 {
		return lineKey + "|" + eventName + "|" + logicalPath + "|"
	}
	hasArray := false
	for _, step := range path {
		if step.array {
			hasArray = true
			break
		}
	}
	if !hasArray {
		return lineKey + "|" + eventName + "|" + logicalPath + "|" + strings.Join(identities, "|")
	}
	logicalIdentities := append([]string(nil), identities...)
	// 数组位置可能在下一块从 1 变为 0，带逻辑 index 的对象必须沿用同一状态。
	// 先替换内层，再替换外层，保持嵌套工具调用的身份一致。
	for i := len(path) - 1; i >= 0; i-- {
		if !path[i].array {
			continue
		}
		prefix := streamPathKey(path[:i+1])
		for _, identity := range identities {
			fieldPath, value, ok := strings.Cut(identity, "=")
			field := strings.TrimPrefix(fieldPath, prefix+".")
			if !ok || field == fieldPath || !isStreamIdentityField(field) {
				continue
			}
			replacement := streamPathKey(path[:i]) + "[" + field + "=" + value + "]"
			logicalPath = strings.ReplaceAll(logicalPath, prefix, replacement)
			for j := range logicalIdentities {
				logicalIdentities[j] = strings.ReplaceAll(logicalIdentities[j], prefix, replacement)
			}
			break
		}
	}
	return lineKey + "|" + eventName + "|" + logicalPath + "|" + strings.Join(logicalIdentities, "|")
}

// appendStreamIdentities 将协议事件里的稳定逻辑索引加入状态键。流式协议常把
// 并行工具调用放在数组位置 0，但通过 index/output_index 等字段区分逻辑流。
func appendStreamIdentities(identities []string, path []streamPathStep, value map[string]interface{}, fields []string) []string {
	var result []string
	copied := false
	for _, key := range fields {
		if !isStreamIdentityField(key) {
			continue
		}
		identity, ok := streamIdentityNumber(value[key])
		if !ok {
			continue
		}
		if !copied {
			result = make([]string, len(identities), len(identities)+1)
			copy(result, identities)
			copied = true
		}
		fieldPath := appendPath(path, streamPathStep{key: key})
		result = append(result, streamPathKey(fieldPath)+"="+identity)
	}
	if !copied {
		return identities
	}
	return result
}

func isStreamIdentityField(key string) bool {
	switch key {
	case "index", "output_index", "content_index", "candidate_index", "tool_call_index", "part_index",
		"outputIndex", "contentIndex", "candidateIndex", "toolCallIndex", "partIndex":
		return true
	case "type", "delta", "text", "content", "choices", "candidates", "parts", "id", "item_id", "call_id",
		"object", "model", "role", "name", "status", "finish_reason", "finishReason", "stop_reason",
		"arguments", "input", "args", "partial_json", "tool_calls", "function", "functionCall", "function_call",
		"item", "response", "message", "usage", "sequence_number", "summary_index", "logprobs", "created":
		return false
	}
	normalized := streamIdentityFieldNormalizer.Replace(strings.ToLower(key))
	switch normalized {
	case "index", "outputindex", "contentindex", "candidateindex", "toolcallindex", "partindex":
		return true
	default:
		return false
	}
}

func streamIdentityNumber(value interface{}) (string, bool) {
	switch typed := value.(type) {
	case json.Number:
		return typed.String(), true
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	default:
		return "", false
	}
}

func setStreamPath(root interface{}, path []streamPathStep, value string) bool {
	current := root
	for index, step := range path {
		last := index == len(path)-1
		if step.array {
			array, ok := current.([]interface{})
			if !ok || step.index < 0 || step.index >= len(array) {
				return false
			}
			if last {
				array[step.index] = value
				return true
			}
			current = array[step.index]
			continue
		}
		object, ok := current.(map[string]interface{})
		if !ok {
			return false
		}
		if last {
			object[step.key] = value
			return true
		}
		current = object[step.key]
	}
	return false
}

func blankStreamStrings(value interface{}) {
	switch typed := value.(type) {
	case map[string]interface{}:
		for key, item := range typed {
			if _, ok := item.(string); ok {
				if !isStreamStructuralField(key) {
					typed[key] = ""
				}
				continue
			}
			blankStreamStrings(item)
		}
	case []interface{}:
		for index, item := range typed {
			if _, ok := item.(string); ok {
				typed[index] = ""
				continue
			}
			blankStreamStrings(item)
		}
	}
}

func isStreamStructuralField(key string) bool {
	return sensitive.IsProtocolStructuralField(key)
}

func sseEventName(event string) string {
	for line := range strings.SplitSeq(event, "\n") {
		if strings.HasPrefix(line, "event:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		}
	}
	return ""
}
