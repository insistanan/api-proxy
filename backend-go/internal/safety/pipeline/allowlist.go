package pipeline

import (
	"context"
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// 放行字面量（字符串级白名单）与自定义规则命中在 hooks 层的辅助实现。
// 检测器保持纯粹（sensitive 包不感知策略），过滤与审计都在策略层完成。

type allowlistIndex struct {
	entries  map[string]struct{}
	patterns []string
	tools    map[string]struct{}
}

func buildAllowlistIndex(settings config.ContentSafetyConfig) allowlistIndex {
	var index allowlistIndex
	if settings.Allowlist.Enabled {
		index.entries = make(map[string]struct{}, len(settings.Allowlist.Entries))
		for _, entry := range settings.Allowlist.Entries {
			if entry == "" {
				continue
			}
			if strings.ContainsRune(entry, '*') {
				index.patterns = append(index.patterns, entry)
			} else {
				index.entries[entry] = struct{}{}
			}
		}
	}
	if settings.Whitelist.Enabled {
		index.tools = make(map[string]struct{}, len(settings.Whitelist.ToolNames))
		for _, name := range settings.Whitelist.ToolNames {
			if name = strings.TrimSpace(name); name != "" {
				index.tools[name] = struct{}{}
			}
		}
	}
	return index
}

func (a allowlistIndex) allowsTool(segment *SafetySegment) bool {
	if len(a.tools) == 0 || segment.Source != safetySourceToolResult && segment.Source != safetySourceToolArgument {
		return false
	}
	_, ok := a.tools[strings.TrimSpace(segment.ToolName)]
	return ok
}

func (a allowlistIndex) hasEntries() bool {
	return len(a.entries) > 0 || len(a.patterns) > 0
}

// allows 判断精确字面量或含 '*' 通配符的模式是否命中放行列表。
func (a allowlistIndex) allows(value string) bool {
	if len(a.entries) > 0 {
		if _, ok := a.entries[value]; ok {
			return true
		}
	}
	for _, pattern := range a.patterns {
		if matchAllowlistWildcard(pattern, value) {
			return true
		}
	}
	return false
}

// matchAllowlistWildcard 线性时间匹配 '*' 通配符，避免正则编译与回溯风险。
func matchAllowlistWildcard(pattern, value string) bool {
	pi, vi := 0, 0
	starIdx, matchIdx := -1, 0
	for vi < len(value) {
		switch {
		case pi < len(pattern) && pattern[pi] == '*':
			starIdx = pi
			matchIdx = vi
			pi++
		case pi < len(pattern) && pattern[pi] == value[vi]:
			pi++
			vi++
		case starIdx >= 0:
			pi = starIdx + 1
			matchIdx++
			vi = matchIdx
		default:
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

// filterAllowlistedMatches 过滤放行字面量与通配符条目；无效区间保留给后续校验。
func filterAllowlistedMatches(matches []sensitive.RedactionMatch, source string, index allowlistIndex) []sensitive.RedactionMatch {
	if !index.hasEntries() || len(matches) == 0 {
		return matches
	}
	kept := make([]sensitive.RedactionMatch, 0, len(matches))
	for _, match := range matches {
		if match.Start < 0 || match.End > len(source) || match.Start > match.End {
			kept = append(kept, match)
			continue
		}
		if !index.allows(source[match.Start:match.End]) {
			kept = append(kept, match)
		}
	}
	return kept
}

// recordAllowlistAllowed 写一条放行字面量审计事件（整段放行留痕，
// 语义对齐 recordWhitelistAllowed 的"已放行"条目）。
func recordAllowlistAllowed(ctx context.Context, metadata HookContext, recorder BlockedLogRecorder, segment SafetySegment) error {
	if recorder == nil {
		return nil
	}
	key := fmt.Sprintf("allowlist\x00%s\x00%s\x00%s", segment.Source, segment.Path, segment.Text)
	if metadata.safetyEventSeen(key) {
		return nil
	}
	err := recordSafetyEvent(ctx, metadata, recorder, key, sensitive.BlockedLog{
		APIType:        metadata.APIType,
		BlockType:      sensitive.BlockTypeAllowlist,
		RuleName:       "allowlist",
		PromptSnippet:  fmt.Sprintf("mode=allowlist source=%s\n整段文本与放行字面量精确相等，跳过全部检测", segment.Source),
		ChannelName:    metadata.ChannelName,
		Model:          metadata.Model,
		RequestID:      metadata.RequestID,
		ConversationID: metadata.ConversationID,
	})
	if err != nil {
		return err
	}
	return nil
}
