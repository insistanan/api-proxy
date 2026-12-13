package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/protocol/codec"
	"io"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

type dangerousCmdSnapshot struct {
	revision   uint64
	settings   config.ContentSafetyConfig
	allow      allowlistIndex
	detector   *sensitive.CmdDetector
	credential *sensitive.CredentialDetector
}

type contentSafetyPostResponseHook struct {
	cfgManager *config.ConfigManager
	recorder   BlockedLogRecorder
	gate       *CmdGate
	mu         sync.Mutex
	snapshot   atomic.Pointer[dangerousCmdSnapshot]
}

func (h *contentSafetyPostResponseHook) Run(ctx context.Context, metadata HookContext, result HookResult) (HookResult, error) {
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if h == nil || h.cfgManager == nil {
		return result, fmt.Errorf("响应安全 Hook 未绑定配置管理器")
	}
	snapshot, err := h.currentSnapshot(metadata.safetySettings, metadata.safetyRevision)
	if err != nil {
		return result, err
	}
	if !snapshot.settings.Enabled || !snapshot.settings.DangerousCmd.Enabled && !snapshot.settings.Credential.Enabled {
		return result, nil
	}
	if snapshot.detector == nil || len(result.ResponseBody) == 0 {
		return result, nil
	}
	if value, ok := decodeJSONValue(result.ResponseBody); ok {
		if snapshot.settings.DangerousCmd.Enabled {
			// 危险命令只检查执行工具，并审核还原后的参数；凭据检查仍使用上游原值，
			// 避免把请求中已脱敏、按契约还原的凭据误报为上游新生成的泄露。
			matches, err := findDangerousToolArguments(snapshot.detector, value, metadata.redactionVault)
			if err != nil {
				return result, err
			}
			reviewed := make(map[string]struct{}, len(matches))
			for _, match := range matches {
				key := sensitive.CommandIdentity(match)
				if _, ok := reviewed[key]; ok {
					continue
				}
				if safetyErr := h.reviewDangerousMatch(ctx, metadata, match); safetyErr != nil {
					return result, safetyErr
				}
				reviewed[key] = struct{}{}
			}
		}
		if root, ok := value.(map[string]interface{}); ok {
			for _, segment := range extractResponseToolArgumentSegments(metadata.APIType, root) {
				if err := scanResponseCredentials(ctx, metadata, h.recorder, snapshot.settings, snapshot.allow, snapshot.credential, segment); err != nil {
					return result, err
				}
			}
		}
	}
	return result, nil
}

// 响应凭据段不可改写：mask/audit 放行并留痕，block 返回命中，由交付方统一记录拦截。
func scanResponseCredentials(ctx context.Context, metadata HookContext, recorder BlockedLogRecorder, settings config.ContentSafetyConfig, allow allowlistIndex, detector *sensitive.CredentialDetector, segment SafetySegment) error {
	if allow.allowsTool(&segment) {
		return recordWhitelistAllowed(ctx, metadata, recorder, segment)
	}
	if allow.allows(segment.Text) {
		return recordAllowlistAllowed(ctx, metadata, recorder, segment)
	}
	matches := detector.FindField(segment.Field, segment.Text)
	matches = filterAllowlistedMatches(matches, segment.Text, allow, false)
	if len(matches) == 0 {
		return nil
	}
	if settings.SensitiveData.Mode != config.ContentSafetyModeBlock {
		return recordSafetyMatches(ctx, metadata, recorder, sensitive.BlockTypeCredential,
			settings.SensitiveData.Mode, segment, segment.Text, matches, &segmentDigest{})
	}
	first := matches[0]
	return &ContentSafetyError{
		BlockType: sensitive.BlockTypeCredential,
		RuleName:  first.Rule,
		Snippet: safetyHitSnippet("block", segment, segment.Text, safetyHit{
			rule: first.Rule, start: first.Start, end: first.End, reveal: "[凭据已隐藏:" + first.Rule + "]",
		}),
	}
}

// reviewDangerousMatch 对非流式响应中的危险命令命中做闸门审查。
// 非流式响应在写回客户端前整段就绪，Review 的阻塞等待即对客户端"挂起"。
// AI 放行后响应立即返回，事后否决无法收回当前响应（onVeto 传 nil），
// 但否决写入的会话黑名单对同对话后续命令生效。
func (h *contentSafetyPostResponseHook) reviewDangerousMatch(ctx context.Context, metadata HookContext, match sensitive.CommandMatch) *ContentSafetyError {
	if h.gate == nil || !h.gate.enabledForRequest(metadata) {
		return dangerousCommandError(match)
	}
	verdict := h.gate.Review(ctx, metadata, match, nil)
	if verdict.Allow {
		return nil
	}
	return commandGateRejection(match, sensitive.CommandIdentity(match), verdict)
}

func commandGateRejection(match sensitive.CommandMatch, commandHash string, verdict GateVerdict) *ContentSafetyError {
	blockType := verdict.BlockType
	if blockType == "" {
		blockType = sensitive.BlockTypeDangerousCmdAI
	}
	return &ContentSafetyError{
		BlockType:   blockType,
		RuleName:    match.Rule,
		Snippet:     fmt.Sprintf("mode=ai_gate source=assistant context=%s\n%s\n裁决: %s", match.Context, match.Command, verdict.Reason),
		Command:     match.Command,
		CommandHash: commandHash,
		AIReview:    verdict.AIReview,
		audited:     verdict.audited,
	}
}

func (h *contentSafetyPostResponseHook) storeDisabledSnapshot(settings config.ContentSafetyConfig, rev uint64) {
	if rev == 0 {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if cur := h.snapshot.Load(); cur != nil && cur.revision >= rev {
		return
	}
	h.snapshot.Store(&dangerousCmdSnapshot{revision: rev, settings: settings})
}

func (h *contentSafetyPostResponseHook) currentSnapshot(requestSettings *config.ContentSafetyConfig, requestRevision uint64) (*dangerousCmdSnapshot, error) {
	if h.cfgManager == nil {
		return nil, fmt.Errorf("响应安全 Hook 未绑定配置管理器")
	}
	if requestSettings == nil {
		if rev := h.cfgManager.ContentSafetyRevision(); rev > 0 {
			if cur := h.snapshot.Load(); cur != nil && cur.revision == rev {
				return cur, nil
			}
		}
	} else if requestRevision > 0 {
		if cur := h.snapshot.Load(); cur != nil && cur.revision == requestRevision {
			return cur, nil
		}
	}
	var (
		settings config.ContentSafetyConfig
		rev      uint64
	)
	if requestSettings != nil {
		settings = *requestSettings
		rev = requestRevision
	} else {
		settings, rev = h.cfgManager.GetContentSafetySnapshot()
	}
	if !settings.Enabled {
		disabled := &dangerousCmdSnapshot{revision: rev, settings: settings}
		if rev > 0 {
			h.storeDisabledSnapshot(settings, rev)
		}
		return disabled, nil
	}
	current := h.snapshot.Load()
	if current != nil && ((rev > 0 && current.revision == rev) || (rev == 0 && reflect.DeepEqual(current.settings, settings))) {
		return current, nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	current = h.snapshot.Load()
	if current != nil && ((rev > 0 && current.revision == rev) || (rev == 0 && reflect.DeepEqual(current.settings, settings))) {
		return current, nil
	}
	detector, err := sensitive.NewCmdDetector(settings.DangerousCmd)
	if err != nil {
		return nil, fmt.Errorf("初始化危险命令检测器失败: %w", err)
	}
	credential, err := sensitive.NewCredentialDetector(settings.Credential)
	if err != nil {
		return nil, fmt.Errorf("初始化响应凭据检测器失败: %w", err)
	}
	next := &dangerousCmdSnapshot{revision: rev, settings: settings, allow: buildAllowlistIndex(settings), detector: detector, credential: credential}
	if current == nil || rev == 0 || rev >= current.revision {
		h.snapshot.Store(next)
	}
	return next, nil
}

func decodeJSONValue(body []byte) (interface{}, bool) {
	var value interface{}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	var trailing interface{}
	if err := decoder.Decode(&trailing); err != io.EOF {
		return nil, false
	}
	return value, true
}

func findDangerousToolArguments(detector *sensitive.CmdDetector, value interface{}, vault *sensitive.Vault) ([]sensitive.CommandMatch, error) {
	if detector == nil {
		return nil, nil
	}
	return collectResponseToolCommands(value, vault, func(name string, arguments any, raw bool) []sensitive.CommandMatch {
		if raw {
			return detector.FindInRawToolInput(name, arguments.(string))
		}
		return detector.FindInNamedToolArguments(name, arguments)
	})
}

func collectResponseToolCommands(value interface{}, vault *sensitive.Vault, scan func(string, any, bool) []sensitive.CommandMatch) ([]sensitive.CommandMatch, error) {
	var matches []sensitive.CommandMatch
	var restoreErr error
	// 只还原执行工具的参数，不重复解析和复制整个响应，也不改动凭据检查使用的原值。
	restoreArguments := func(arguments interface{}) (interface{}, error) {
		if vault == nil || !vault.CanRestore() {
			return arguments, nil
		}
		encoded, isText := arguments.(string)
		if !isText {
			body, err := json.Marshal(arguments)
			if err != nil {
				return nil, fmt.Errorf("序列化待审核工具参数失败: %w", err)
			}
			encoded = string(body)
		}
		restored, err := vault.RestoreToolJSON([]byte(encoded))
		if err != nil {
			return nil, fmt.Errorf("还原待审核工具参数失败: %w", err)
		}
		if isText {
			return string(restored), nil
		}
		decoded, ok := decodeJSONValue(restored)
		if !ok {
			return nil, fmt.Errorf("已还原工具参数不是完整有效的 JSON")
		}
		return decoded, nil
	}
	var walk func(interface{}, bool)
	walk = func(current interface{}, toolContext bool) {
		if restoreErr != nil {
			return
		}
		switch typed := current.(type) {
		case []interface{}:
			for _, item := range typed {
				walk(item, toolContext)
			}
		case map[string]interface{}:
			if equalString(typed["type"], "custom_tool_call") {
				if !sensitive.IsExecutionTool(codec.StringValue(typed["name"])) {
					return
				}
				if input, ok := typed["input"].(string); ok {
					if vault != nil && vault.CanRestore() {
						input = vault.Restore(input)
						if err := vault.Err(); err != nil {
							restoreErr = fmt.Errorf("还原待审核工具输入失败: %w", err)
							return
						}
					}
					matches = append(matches, scan(codec.StringValue(typed["name"]), input, true)...)
				} else {
					matches = append(matches, sensitive.CommandMatch{Rule: "invalid_tool_arguments", Context: "tool", ToolName: codec.StringValue(typed["name"])})
				}
				return
			}
			isCall := toolContext || equalString(typed["type"], "tool_use") || equalString(typed["type"], "function_call")
			if isCall {
				for _, field := range []string{"input", "arguments", "args"} {
					if arguments, exists := typed[field]; exists {
						if !sensitive.IsExecutionTool(codec.StringValue(typed["name"])) {
							return
						}
						arguments, restoreErr = restoreArguments(arguments)
						if restoreErr != nil {
							return
						}
						matches = append(matches, scan(codec.StringValue(typed["name"]), arguments, false)...)
						return
					}
				}
			}
			keys := sortedMapKeys(typed)
			for _, key := range keys {
				// 只向实际工具容器传递标记，id/name/type 等结构字符串不是执行输入。
				walk(typed[key], isToolArgumentKey(key) || key == "function")
			}
		}
	}
	walk(value, false)
	if restoreErr != nil {
		return nil, restoreErr
	}
	return matches, nil
}

func sortedMapKeys(value map[string]interface{}) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	if len(keys) > 1 {
		sort.Strings(keys)
	}
	return keys
}

func dangerousCommandError(match sensitive.CommandMatch) *ContentSafetyError {
	return &ContentSafetyError{
		BlockType:   sensitive.BlockTypeDangerousCmd,
		RuleName:    match.Rule,
		Snippet:     fmt.Sprintf("mode=block source=assistant context=%s\n%s", match.Context, match.Command),
		Command:     match.Command,
		CommandHash: sensitive.CommandIdentity(match),
	}
}

func isToolArgumentKey(key string) bool {
	switch strings.ToLower(key) {
	case "arguments", "input", "tool_use", "tool_call", "tool_calls", "function_call", "functioncall":
		return true
	default:
		return false
	}
}
