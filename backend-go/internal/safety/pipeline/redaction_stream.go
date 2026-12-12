package pipeline

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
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

// RestoreAttachedSSEEvent 对已完成协议转换、即将写给客户端的 SSE 事件执行
// 请求级精确还原。待审核工具及必要后续事件按原顺序暂存，审核完成后才交付。
// 不同 JSON 字段路径使用独立增量状态，避免正文与并行工具参数串接。
func RestoreAttachedSSEEvent(c requestContextGetter, event string) (string, error) {
	return InspectAttachedSSEEvent(c, event, nil)
}

// InspectAttachedSSEEvent 在同一份最终出站数据上提取工具、判定边界和还原。
// inspect 只读借用当前行，不能修改或保留它。
func InspectAttachedSSEEvent(c requestContextGetter, event string, inspect func(int, map[string]any) error) (string, error) {
	attached, err := attachedPipelineFromContext(c)
	if err != nil {
		if finishErr := FinishAttachedStreamSafetyEvent(c, event); finishErr != nil {
			return "", finishErr
		}
		return event, wrapContentSafetyHookError(err)
	}
	if attached == nil {
		return event, nil
	}
	if err := AttachedStreamVetoError(c); err != nil {
		return "", err
	}
	parsed, err := parseSafetyEvent(event, inspect)
	if err != nil {
		return "", err
	}
	boundary := parsed.boundary
	if err := finishAttachedStreamSafetyEvent(c, boundary); err != nil {
		return "", err
	}
	if event == "" {
		return event, nil
	}
	attached.streamMu.Lock()
	if len(attached.toolArgs) == 0 && len(attached.toolDelivery) == 0 {
		attached.streamMu.Unlock()
		return restoreAttachedSSEEvent(attached, event, parsed)
	}
	events := attached.prepareToolDelivery(event)
	attached.streamMu.Unlock()
	if len(events) == 0 {
		return "", nil
	}
	if len(events) == 1 {
		return restoreAttachedSSEEvent(attached, events[0], parsed)
	}
	var output strings.Builder
	for i, pending := range events {
		current := parsed
		if i != len(events)-1 {
			current, err = parseSafetyEvent(pending, nil)
			if err != nil {
				return "", err
			}
		}
		restored, err := restoreAttachedSSEEvent(attached, pending, current)
		if err != nil {
			return "", err
		}
		output.WriteString(restored)
	}
	return output.String(), nil
}

// prepareToolDelivery 由 streamMu 保护。保持事件顺序，避免工具结束事件先于其参数交付。
func (a *attachedHookPipeline) prepareToolDelivery(event string) []string {
	pending := false
	for _, state := range a.toolArgs {
		needsReview := a.streamSettings.DangerousCmd.Enabled && sensitive.IsExecutionTool(state.name) ||
			a.streamSettings.Credential.Enabled && a.streamMaskMode == config.ContentSafetyModeBlock ||
			reversibleRedactionEnabled(a.streamSettings)
		if needsReview && !state.finished {
			pending = true
			break
		}
	}
	if !pending {
		// 审核结束后按原顺序释放，不能提前交付尚未完整检查的工具参数。
		events := append(a.toolDelivery, event)
		a.toolDelivery = nil
		return events
	}
	a.toolDelivery = append(a.toolDelivery, event)
	return nil
}

func restoreAttachedSSEEvent(attached *attachedHookPipeline, event string, parsed safetyEvent) (string, error) {
	if attached.vault == nil || !attached.vault.CanRestore() || event == "" {
		return event, nil
	}
	boundary := parsed.boundary
	attached.streamMu.Lock()
	defer attached.streamMu.Unlock()
	if err := attached.vault.Err(); err != nil {
		return "", wrapContentSafetyHookError(err)
	}

	prefix := ""
	terminal := boundary.terminal
	branches := boundary.branches
	if len(boundary.stoppedTools) > 0 {
		branches = append(append([]string(nil), branches...), boundary.stoppedTools...)
	}
	if terminal || len(branches) > 0 {
		if terminal {
			branches = nil
		}
		drained, drainErr := drainStreamRestorationLocked(attached, branches)
		if drainErr != nil {
			return event, wrapContentSafetyHookError(drainErr)
		}
		prefix = strings.Join(drained, "")
	}
	eventName := sseEventName(event)
	lineIndex := 0
	rewritten, changed := codec.RewriteSSEDataLines(event, func(payload string) (string, bool) {
		currentLine := lineIndex
		lineIndex++
		if payload == "" || payload == codec.SSEDoneMarker {
			return payload, false
		}
		value := parsed.values[currentLine]
		valueChanged := restoreStreamValue(attached, value, value, fmt.Sprintf("line[%d]", currentLine), nil, nil, eventName, false)
		if !valueChanged {
			return payload, false
		}
		body, err := codec.MarshalJSONNoEscape(value)
		if err != nil {
			attached.restoreErr = fmt.Errorf("编码已还原 SSE 数据失败: %w", err)
			return payload, false
		}
		return string(body), true
	})
	if !changed {
		rewritten = event
	}
	if attached.restoreErr != nil {
		return "", wrapContentSafetyHookError(attached.restoreErr)
	}
	if err := attached.vault.Err(); err != nil {
		return "", wrapContentSafetyHookError(err)
	}
	return prefix + rewritten, nil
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

func (a *attachedHookPipeline) restorer(key string, jsonEncoded ...bool) *sensitive.StreamRestorer {
	if a.restorers == nil {
		a.restorers = make(map[string]*sensitive.StreamRestorer)
	}
	if a.restorePending == nil {
		a.restorePending = make(map[string]streamRestoreTemplate)
	}
	if current := a.restorers[key]; current != nil {
		return current
	}
	current := sensitive.NewStreamRestorer(a.vault)
	if len(jsonEncoded) > 0 && jsonEncoded[0] {
		current = sensitive.NewJSONStreamRestorer(a.vault)
	}
	a.restorers[key] = current
	return current
}

func (a *attachedHookPipeline) deleteRestorePending(key string) {
	delete(a.restorePending, key)
}

// DrainAttachedStreamRestoration 将流结束时尚未组成完整占位符的前缀原样释放。
func DrainAttachedStreamRestoration(c requestContextGetter) ([]string, error) {
	if err := FlushAttachedStreamHooks(c); err != nil {
		return nil, err
	}
	attached, err := attachedPipelineFromContext(c)
	if err != nil || attached == nil {
		return nil, wrapContentSafetyHookError(err)
	}
	attached.streamMu.Lock()
	pending := attached.toolDelivery
	attached.toolDelivery = nil
	attached.streamMu.Unlock()
	result := make([]string, 0, len(pending)+1)
	for _, event := range pending {
		parsed, err := parseSafetyEvent(event, nil)
		if err != nil {
			return nil, err
		}
		restored, err := restoreAttachedSSEEvent(attached, event, parsed)
		if err != nil {
			return nil, err
		}
		result = append(result, restored)
	}
	attached.streamMu.Lock()
	defer attached.streamMu.Unlock()
	drained, err := drainStreamRestorationLocked(attached, nil)
	if err != nil {
		return nil, err
	}
	return append(result, drained...), nil
}

func drainStreamRestorationLocked(attached *attachedHookPipeline, branches []string) ([]string, error) {
	if attached == nil || len(attached.restorePending) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(attached.restorePending))
	for key := range attached.restorePending {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(keys))
	for _, key := range keys {
		template := attached.restorePending[key]
		if len(branches) > 0 && !restoreTemplateMatchesBranch(template, branches) {
			continue
		}
		restorer := attached.restorers[key]
		if restorer == nil {
			return nil, fmt.Errorf("流式还原状态 %q 缺少还原器", key)
		}
		pending := restorer.Flush()
		if err := attached.vault.Err(); err != nil {
			return nil, wrapContentSafetyHookError(err)
		}
		if pending == "" {
			attached.deleteRestorePending(key)
			continue
		}
		cloneBody, err := codec.MarshalJSONNoEscape(template.value)
		if err != nil {
			return nil, fmt.Errorf("序列化流式还原模板失败: %w", err)
		}
		var clone interface{}
		decoder := json.NewDecoder(strings.NewReader(string(cloneBody)))
		decoder.UseNumber()
		if err := decoder.Decode(&clone); err != nil {
			return nil, fmt.Errorf("复制流式还原模板失败: %w", err)
		}
		blankStreamStrings(clone)
		if !setStreamPath(clone, template.path, pending) {
			return nil, fmt.Errorf("恢复流式还原路径 %q 失败", streamPathKey(template.path))
		}
		payload, err := codec.MarshalJSONNoEscape(clone)
		if err != nil {
			return nil, fmt.Errorf("序列化流式还原残片失败: %w", err)
		}
		if template.eventName != "" {
			result = append(result, "event: "+template.eventName+"\n")
		}
		result = append(result, "data: "+string(payload)+"\n\n")
		attached.deleteRestorePending(key)
	}
	return result, nil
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
	var builder strings.Builder
	for _, step := range path {
		if step.array {
			fmt.Fprintf(&builder, "[%d]", step.index)
		} else {
			builder.WriteByte('.')
			builder.WriteString(step.key)
		}
	}
	return builder.String()
}

func streamStateKey(lineKey, eventName string, path []streamPathStep, identities []string) string {
	logicalPath := streamPathKey(path)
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
	result := append([]string(nil), identities...)
	for _, key := range fields {
		if !isStreamIdentityField(key) {
			continue
		}
		identity, ok := streamIdentityNumber(value[key])
		if !ok {
			continue
		}
		fieldPath := appendPath(path, streamPathStep{key: key})
		result = append(result, streamPathKey(fieldPath)+"="+identity)
	}
	return result
}

func isStreamIdentityField(key string) bool {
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
		return fmt.Sprintf("%g", typed), true
	case int:
		return fmt.Sprintf("%d", typed), true
	case int64:
		return fmt.Sprintf("%d", typed), true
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
	part := fmt.Sprint(fallback)
	if index != nil {
		if explicit := strings.TrimSpace(fmt.Sprint(index)); explicit != "" {
			part = explicit
		}
	}
	if field == "choices" {
		return "chat.choice." + part + "."
	}
	if field == "candidates" {
		return "gemini.candidate." + part + "."
	}
	return ""
}
