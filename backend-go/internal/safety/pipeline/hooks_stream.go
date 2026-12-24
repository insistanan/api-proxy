package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/safety/sensitive"
	"strings"
)

const defaultStreamToolArgumentKey = "default"

type streamToolArgumentState struct {
	body     strings.Builder
	name     string
	rawInput bool
	started  bool
	inString bool
	escaped  bool
	closed   bool
	scanned  bool
	finished bool
	ignored  bool
	stack    []byte
	digest   [sha256.Size]byte
}

func (s *streamToolArgumentState) append(fragment string) error {
	for index := 0; index < len(fragment); index++ {
		current := fragment[index]
		if !s.started {
			if current == ' ' || current == '\r' || current == '\n' || current == '\t' {
				continue
			}
			s.started = true
		}
		if s.rawInput {
			continue
		}
		if s.closed {
			if current != ' ' && current != '\r' && current != '\n' && current != '\t' {
				return fmt.Errorf("工具参数 JSON 结束后仍包含额外内容")
			}
			continue
		}
		if s.inString {
			if s.escaped {
				s.escaped = false
			} else if current == '\\' {
				s.escaped = true
			} else if current == '"' {
				s.inString = false
				if len(s.stack) == 0 {
					s.closed = true
				}
			}
			continue
		}
		switch current {
		case '"':
			s.inString = true
		case '{', '[':
			s.stack = append(s.stack, current)
		case '}', ']':
			if len(s.stack) == 0 || current == '}' && s.stack[len(s.stack)-1] != '{' || current == ']' && s.stack[len(s.stack)-1] != '[' {
				return fmt.Errorf("工具参数 JSON 括号不匹配")
			}
			s.stack = s.stack[:len(s.stack)-1]
			s.closed = len(s.stack) == 0
		}
	}
	s.body.WriteString(fragment)
	return nil
}

func (a *attachedHookPipeline) finishStreamBranch(c requestContextGetter, key string) error {
	for toolKey, tool := range a.toolArgs {
		if strings.HasPrefix(toolKey, key) {
			if err := a.scanStreamToolArguments(c, toolKey); err != nil {
				return err
			}
			tool.finished = true
		}
	}
	return nil
}

// FeedAttachedStreamToolArgumentsForKey 只拼接同一工具的完整参数，不截断 JSON 前缀。
func FeedAttachedStreamToolArgumentsForKey(c requestContextGetter, key, fragment string, toolNames ...string) error {
	return feedAttachedStreamToolArguments(c, key, fragment, false, false, toolNames...)
}

// FeedAttachedStreamToolArgumentsSnapshot 检查协议中的完整参数快照，并校验其与已审核增量一致。
func FeedAttachedStreamToolArgumentsSnapshot(c requestContextGetter, key, arguments string, toolNames ...string) error {
	return feedAttachedStreamToolArguments(c, key, arguments, true, false, toolNames...)
}

// FeedAttachedStreamToolInput 处理 Responses 自定义工具的原始输入，在完整快照或终止前审核。
func FeedAttachedStreamToolInput(c requestContextGetter, key, input string, snapshot bool, toolName string) error {
	return feedAttachedStreamToolArguments(c, key, input, snapshot, true, toolName)
}

// StreamToolArgument 是各协议流事件提取出的一次工具参数增量或完整快照。
type StreamToolArgument struct {
	Key      string
	Fragment string
	Name     string
	Snapshot bool
	// RawInput 表示工具参数是未经 JSON 包装的原始输入（Responses 自定义工具）。
	RawInput bool
}

// FeedAttachedStreamToolArgument 按参数形态选择校验路径，统一各协议流式入口的调用方式。
func FeedAttachedStreamToolArgument(c requestContextGetter, arg StreamToolArgument) error {
	if arg.RawInput {
		return FeedAttachedStreamToolInput(c, arg.Key, arg.Fragment, arg.Snapshot, arg.Name)
	}
	if arg.Snapshot {
		return FeedAttachedStreamToolArgumentsSnapshot(c, arg.Key, arg.Fragment, arg.Name)
	}
	return FeedAttachedStreamToolArgumentsForKey(c, arg.Key, arg.Fragment, arg.Name)
}

func feedAttachedStreamToolArguments(c requestContextGetter, key, fragment string, snapshot, rawInput bool, toolNames ...string) error {
	attached, err := lockAttachedStreamScanner(c)
	if err != nil || attached == nil {
		return err
	}
	defer attached.streamMu.Unlock()
	policy := attached.responsePolicy
	if policy == nil || !policy.settings.Enabled {
		return nil
	}
	redactionEnabled := reversibleRedactionEnabled(policy.settings)
	if !policy.settings.DangerousCmd.Enabled && !policy.settings.Credential.Enabled && !redactionEnabled {
		return nil
	}
	if len(toolNames) > 1 {
		return wrapContentSafetyHookError(fmt.Errorf("工具参数只能绑定一个工具名"))
	}
	key = strings.TrimSpace(key)
	if key == "" {
		key = defaultStreamToolArgumentKey
	}
	if attached.toolArgs == nil {
		attached.toolArgs = make(map[string]*streamToolArgumentState)
	}
	state := attached.toolArgs[key]
	if state == nil {
		state = &streamToolArgumentState{rawInput: rawInput}
		attached.toolArgs[key] = state
	} else if state.rawInput != rawInput {
		return wrapContentSafetyHookError(fmt.Errorf("同一工具调用的参数类型发生变化"))
	}
	if len(toolNames) == 1 && toolNames[0] != "" {
		if (state.name != "" || state.scanned) && state.name != toolNames[0] {
			return wrapContentSafetyHookError(fmt.Errorf("同一工具调用的工具名发生变化"))
		}
		state.name = toolNames[0]
	}
	if state.name != "" && !sensitive.IsExecutionTool(state.name) && !policy.settings.Credential.Enabled && !redactionEnabled {
		// 非执行工具没有响应凭据策略时只保留身份，文件内容无需累积或解析。
		state.ignored = true
		state.finished = true
		state.body.Reset()
	}
	if state.ignored {
		return nil
	}
	if snapshot && state.scanned {
		digest, err := streamToolArgumentDigest(fragment, state.rawInput)
		if err != nil {
			return wrapContentSafetyHookError(err)
		}
		if digest != state.digest {
			return wrapContentSafetyHookError(fmt.Errorf("工具参数最终快照与已审核内容不一致"))
		}
		return nil
	}
	if state.scanned {
		if strings.TrimSpace(fragment) != "" {
			return wrapContentSafetyHookError(fmt.Errorf("工具参数已完成，不能继续追加执行内容"))
		}
		return nil
	}
	if snapshot {
		if state.body.Len() > 0 && !strings.HasPrefix(fragment, state.body.String()) {
			return wrapContentSafetyHookError(fmt.Errorf("工具参数快照与先前增量不一致"))
		}
		fragment = fragment[state.body.Len():]
	}
	if err := state.append(fragment); err != nil {
		return wrapContentSafetyHookError(err)
	}
	if state.closed || snapshot {
		if err := attached.scanStreamToolArguments(c, key); err != nil {
			return err
		}
		// Gemini 函数参数是完整快照，没有独立的参数增量和工具结束事件。
		if strings.HasPrefix(key, "gemini.") {
			state.finished = true
		}
	}
	return nil
}

func streamToolArgumentDigest(arguments string, rawInput bool) ([sha256.Size]byte, error) {
	if rawInput {
		return sha256.Sum256([]byte(arguments)), nil
	}
	if strings.TrimSpace(arguments) == "" {
		arguments = "{}"
	}
	if decoded, ok := decodeJSONValue([]byte(arguments)); ok {
		return decodedToolDigest(decoded)
	}
	return [sha256.Size]byte{}, fmt.Errorf("工具参数不是完整有效的 JSON")
}

func decodedToolDigest(value any) ([sha256.Size]byte, error) {
	body, err := json.Marshal(value)
	if err != nil {
		return [sha256.Size]byte{}, fmt.Errorf("序列化工具参数失败: %w", err)
	}
	return sha256.Sum256(body), nil
}

// scanStreamToolArguments 只审核完整值，JSON 解码失败时不能退回未解码文本放行。
func (a *attachedHookPipeline) scanStreamToolArguments(c requestContextGetter, key string) error {
	state := a.toolArgs[key]
	if state == nil || state.scanned || state.ignored {
		return nil
	}
	if !state.started && !state.rawInput {
		if err := state.append("{}"); err != nil {
			return wrapContentSafetyHookError(err)
		}
	}
	toolArgs := state.body.String()
	var value any = toolArgs
	var digest [sha256.Size]byte
	var digestErr error
	if state.rawInput {
		digest = sha256.Sum256([]byte(toolArgs))
	} else {
		decoded, ok := decodeJSONValue([]byte(toolArgs))
		if !ok {
			return wrapContentSafetyHookError(fmt.Errorf("工具参数不是完整有效的 JSON"))
		}
		value = decoded
		digest, digestErr = decodedToolDigest(decoded)
		if digestErr != nil {
			return wrapContentSafetyHookError(digestErr)
		}
	}
	policy := a.responsePolicy
	if policy == nil {
		return nil
	}
	reviewArgs := toolArgs
	redactionEnabled := reversibleRedactionEnabled(policy.settings)
	if redactionEnabled && a.vault != nil {
		var err error
		if state.rawInput {
			err = a.vault.ValidateToolText(toolArgs)
			reviewArgs = a.vault.Restore(toolArgs)
		} else if strings.Contains(toolArgs, "MASKED_") || strings.ContainsRune(toolArgs, '\\') {
			// 无标记、无转义时，完整解码值与逐片还原必然相同。
			var restored []byte
			restored, err = a.vault.RestoreToolJSON([]byte(toolArgs))
			if err == nil {
				reviewArgs = string(restored)
				// 逐片段替换只理解一层 JSON 转义。交付前比较完整值，拒绝
				// Unicode 转义标记或嵌套 JSON 导致的错误还原，不能执行坏参数。
				restorer := sensitive.NewJSONStreamRestorer(a.vault)
				streamed := restorer.Feed(toolArgs) + restorer.Flush()
				if streamed != reviewArgs {
					expected, expectedErr := streamToolArgumentDigest(reviewArgs, false)
					actual, actualErr := streamToolArgumentDigest(streamed, false)
					if expectedErr != nil || actualErr != nil || expected != actual {
						err = fmt.Errorf("工具参数包含无法安全逐片段还原的 JSON 转义，请使用非流式请求")
					}
				}
			}
		}
		if err != nil {
			return wrapContentSafetyHookError(err)
		}
		if err := a.vault.Err(); err != nil {
			return wrapContentSafetyHookError(err)
		}
	}
	if policy.settings.DangerousCmd.Enabled && sensitive.IsExecutionTool(state.name) && !redactionEnabled && a.vault != nil && a.vault.CanRestore() {
		if state.rawInput {
			reviewArgs = a.vault.Restore(toolArgs)
			if err := a.vault.Err(); err != nil {
				return wrapContentSafetyHookError(err)
			}
		} else {
			restored, err := a.vault.RestoreToolJSON([]byte(toolArgs))
			if err != nil {
				return wrapContentSafetyHookError(err)
			}
			reviewArgs = string(restored)
		}
	}
	var matches []sensitive.CommandMatch
	if state.rawInput {
		matches = attachedStreamDetector(a).FindInRawToolInput(state.name, reviewArgs)
	} else {
		var reviewValue any = reviewArgs
		if reviewArgs == toolArgs {
			switch value.(type) {
			case map[string]any, []any:
				reviewValue = value
			}
		}
		matches = attachedStreamDetector(a).FindInNamedToolArguments(state.name, reviewValue)
	}
	for _, match := range matches {
		if safetyErr := gateReviewDangerousCommand(attachedRequestContext(c), c, a, a.currentMetadata(), match); safetyErr != nil {
			return a.recordContentSafetyError(attachedRequestContext(c), a.currentMetadata(), safetyErr)
		}
	}
	if policy.settings.Credential.Enabled {
		segments := make([]SafetySegment, 0)
		appendImmutableJSONSegmentWithTool(&segments, a.currentMetadata().APIType, safetySourceToolArgument, fmt.Sprintf("stream.tool_arguments[%q]", key), value, state.name)
		for _, segment := range segments {
			segment.privatePath = true // 路径包含上游工具调用 ID。
			if err := scanAttachedStreamCredentials(c, a, segment); err != nil {
				return wrapContentSafetyHookError(err)
			}
		}
	}
	state.digest = digest
	state.scanned = true
	state.body.Reset()
	return nil
}

func scanAttachedStreamCredentials(c requestContextGetter, attached *attachedHookPipeline, segment SafetySegment) error {
	if attached == nil || attached.pipeline == nil || attached.responsePolicy == nil || attached.responsePolicy.credential == nil {
		return nil
	}
	metadata := attached.currentMetadata()
	policy := attached.responsePolicy
	err := scanResponseCredentials(attachedRequestContext(c), metadata, attached.pipeline.blockedLogRecorder, policy.settings, policy.allow, policy.credential, segment)
	if ContentSafetyErrorFrom(err) != nil {
		return attached.recordContentSafetyError(attachedRequestContext(c), metadata, err)
	}
	return err
}

// FlushAttachedStreamHooks 必须在协议终止事件写出前调用。
func FlushAttachedStreamHooks(c requestContextGetter) error {
	attached, err := lockAttachedStreamScanner(c)
	if err != nil || attached == nil {
		return err
	}
	defer attached.streamMu.Unlock()
	for key, state := range attached.toolArgs {
		if !state.scanned {
			if err := attached.scanStreamToolArguments(c, key); err != nil {
				return err
			}
		}
		state.finished = true
	}
	return nil
}

// FinishAttachedStreamSafetyEvent 覆盖先收到工具结束、后收到整流结束的协议。
func FinishAttachedStreamSafetyEvent(c requestContextGetter, event string) error {
	parsed, err := parseSafetyEvent(event, nil)
	if err != nil {
		return err
	}
	return finishAttachedStreamSafetyEvent(c, parsed.boundary)
}

func finishAttachedStreamSafetyEvent(c requestContextGetter, boundary streamSafetyBoundary) error {
	if boundary.terminal {
		return FlushAttachedStreamHooks(c)
	}
	if len(boundary.branches) == 0 && len(boundary.stoppedTools) == 0 {
		return AttachedStreamVetoError(c)
	}
	attached, err := lockAttachedStreamScanner(c)
	if err != nil || attached == nil {
		return err
	}
	defer attached.streamMu.Unlock()
	for _, key := range boundary.branches {
		if err := attached.finishStreamBranch(c, key); err != nil {
			return err
		}
	}
	for _, key := range boundary.stoppedTools {
		if err := attached.scanStreamToolArguments(c, key); err != nil {
			return err
		}
		if state := attached.toolArgs[key]; state != nil {
			state.finished = true
		}
	}
	return nil
}

func attachedRequestContext(c requestContextGetter) context.Context {
	return c.RequestContext()
}

// ContentSafetyJSON 返回协议错误载荷，由 HTTP 接入层负责写回。
func ContentSafetyJSON(c requestContextGetter, err error) (any, error) {
	apiType, metadata, safetyErr, lookupErr := attachedSafetyError(c, err)
	if lookupErr != nil {
		return nil, lookupErr
	}
	return contentSafetyErrorPayload(apiType, metadata, safetyErr.Error(), safetyErr.Code(), false)
}

// ContentSafetySSE 返回完整错误与终态事件，保持各协议的终止约定。
func ContentSafetySSE(c requestContextGetter, err error, hookError bool) ([]byte, error) {
	var payload any
	var eventName, apiType, code, message string
	var payloadErr error
	if hookError {
		attached, lookupErr := attachedPipelineFromContext(c)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if attached == nil {
			return nil, fmt.Errorf("内容安全错误缺少已绑定的协议上下文")
		}
		metadata := attached.currentMetadata()
		apiType, code, message = metadata.APIType, "CONTENT_SAFETY_HOOK_ERROR", "内容安全检查失败"
		payload, eventName, payloadErr = contentSafetyStreamErrorPayload(apiType, metadata, message, code, true)
	} else {
		protocol, metadata, safetyErr, lookupErr := attachedSafetyError(c, err)
		if lookupErr != nil {
			return nil, lookupErr
		}
		apiType, code, message = protocol, safetyErr.Code(), safetyErr.Error()
		payload, eventName, payloadErr = contentSafetyStreamErrorPayload(apiType, metadata, safetyErr.Error(), safetyErr.Code(), false)
	}
	if payloadErr != nil {
		return nil, payloadErr
	}
	body, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return nil, marshalErr
	}
	var event strings.Builder
	if eventName != "" {
		event.WriteString("event: " + eventName + "\n")
	}
	event.WriteString("data: ")
	event.Write(body)
	event.WriteString("\n\n")
	event.WriteString(streamTerminatorForAPI(apiType, code, message))
	return []byte(event.String()), nil
}

func streamTerminatorForAPI(apiType, code, message string) string {
	switch strings.ToLower(apiType) {
	case "messages":
		return "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	case "responses":
		if code == "" {
			code = "stream_failed"
		}
		if message == "" {
			message = "Responses 流已失败"
		}
		payload, err := json.Marshal(map[string]any{
			"type": "response.failed",
			"response": map[string]any{
				"id":     "",
				"object": "response",
				"status": "failed",
				"error": map[string]any{
					"code":    code,
					"message": message,
				},
			},
		})
		if err != nil {
			return ""
		}
		return "event: response.failed\ndata: " + string(payload) + "\n\n"
	case "chat":
		return "data: [DONE]\n\n"
	case "gemini", "images":
		return ""
	default:
		return ""
	}
}

func attachedSafetyError(c requestContextGetter, err error) (string, HookContext, *ContentSafetyError, error) {
	attached, lookupErr := attachedPipelineFromContext(c)
	if lookupErr != nil {
		return "", HookContext{}, nil, lookupErr
	}
	if attached == nil {
		return "", HookContext{}, nil, fmt.Errorf("内容安全错误缺少已绑定的协议上下文")
	}
	safetyErr := ContentSafetyErrorFrom(err)
	if safetyErr == nil {
		return "", HookContext{}, nil, fmt.Errorf("错误不是内容安全拦截错误: %w", err)
	}
	metadata := attached.currentMetadata()
	return metadata.APIType, metadata, safetyErr, nil
}

func contentSafetyErrorPayload(apiType string, metadata HookContext, message, code string, hookError bool) (any, error) {
	errorType, status, statusName := "content_safety_error", 403, "PERMISSION_DENIED"
	if hookError {
		errorType, status, statusName = "api_error", 500, "INTERNAL"
	}
	switch apiType {
	case "messages":
		payload := map[string]any{
			"type":  "error",
			"error": map[string]any{"type": errorType, "message": message, "code": code},
		}
		if metadata.RequestID != "" {
			payload["request_id"] = metadata.RequestID
		}
		return payload, nil
	case "responses", "chat", "images":
		return map[string]any{
			"error": map[string]any{"message": message, "type": errorType, "param": nil, "code": code},
		}, nil
	case "gemini":
		return map[string]any{
			"error": map[string]any{
				"code": status, "message": message, "status": statusName,
				"details": []any{map[string]any{
					"@type":  "type.googleapis.com/google.rpc.ErrorInfo",
					"reason": code,
					"domain": "api-proxy",
				}},
			},
		}, nil
	default:
		return nil, fmt.Errorf("不支持的内容安全错误协议 %q", apiType)
	}
}

func contentSafetyStreamErrorPayload(apiType string, metadata HookContext, message, code string, hookError bool) (any, string, error) {
	if apiType == "responses" {
		return map[string]any{"type": "error", "code": code, "message": message, "param": nil}, "error", nil
	}
	payload, err := contentSafetyErrorPayload(apiType, metadata, message, code, hookError)
	if err != nil && !hookError {
		return nil, "", fmt.Errorf("不支持的内容安全流错误协议 %q", apiType)
	}
	event := ""
	if apiType == "messages" {
		event = "error"
	}
	return payload, event, err
}

func attachedPipelineFromContext(c requestContextGetter) (*attachedHookPipeline, error) {
	if c == nil {
		return nil, nil
	}
	value, exists := c.Get(contentSafetyPipelineKey)
	if !exists || value == nil {
		return nil, nil
	}
	attached, ok := value.(*attachedHookPipeline)
	if !ok || attached == nil || attached.pipeline == nil {
		return nil, fmt.Errorf("内容安全管道绑定数据无效")
	}
	return attached, nil
}

// 成功返回已持有 streamMu，调用方负责释放；初始化失败时在此释放。
func lockAttachedStreamScanner(c requestContextGetter) (*attachedHookPipeline, error) {
	if err := AttachedStreamVetoError(c); err != nil {
		return nil, err
	}
	attached, err := attachedPipelineFromContext(c)
	if err != nil || attached == nil {
		return nil, wrapContentSafetyHookError(err)
	}
	attached.streamMu.Lock()
	if err := ensureAttachedStreamScanner(attached); err != nil {
		attached.streamMu.Unlock()
		return nil, wrapContentSafetyHookError(err)
	}
	return attached, nil
}

func ensureAttachedStreamScanner(attached *attachedHookPipeline) error {
	if attached.responsePolicy != nil {
		return nil
	}
	if hook := attached.pipeline.postResponse; hook != nil {
		meta := attached.currentMetadata()
		snapshot, err := hook.currentSnapshot(meta.safetySettings, meta.safetyRevision)
		if err != nil {
			return err
		}
		// 响应策略快照在扫描器初始化时一次性固化，流式与非流式共用同一只读策略对象。
		attached.responsePolicy = snapshot
		return nil
	}
	return fmt.Errorf("响应安全管道缺少流式危险命令 Hook")
}

func attachedStreamDetector(attached *attachedHookPipeline) *sensitive.CmdDetector {
	if attached == nil || attached.responsePolicy == nil {
		return nil
	}
	return attached.responsePolicy.detector
}
