package pipeline

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/safety/sensitive"
)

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
	if inspect == nil {
		if fastEvent, handled, fastErr := tryFastInspectSSEEvent(attached, event); handled {
			return fastEvent, fastErr
		}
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
	var settings config.ContentSafetyConfig
	if a.responsePolicy != nil {
		settings = a.responsePolicy.settings
	}
	for _, state := range a.toolArgs {
		needsReview := settings.DangerousCmd.Enabled && sensitive.IsExecutionTool(state.name) ||
			settings.Credential.Enabled && settings.SensitiveData.Mode == config.ContentSafetyModeBlock ||
			reversibleRedactionEnabled(settings)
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
		lineKey := "line[0]"
		if currentLine != 0 {
			lineKey = "line[" + strconv.Itoa(currentLine) + "]"
		}
		valueChanged := restoreStreamValue(attached, value, value, lineKey, nil, nil, eventName, false)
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
