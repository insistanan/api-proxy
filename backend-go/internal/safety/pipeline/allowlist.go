package pipeline

import (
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

// buildAllowlistIndex 构建放行索引。
// 规则语义严格分离：
//   - Allowlist.Entries 始终按精确字面量匹配（即使含 '*' 也不展开通配），兼容升级前旧条目与日志页一键精确放行；
//   - Allowlist.Patterns 显式按 '*' 通配模式匹配，仅作用于显式配置的通配规则；
//   - Whitelist.ToolNames 按工具名放行 tool_result / tool_argument，优先级高于放行字面量与通配模式。
func buildAllowlistIndex(settings config.ContentSafetyConfig) allowlistIndex {
	var index allowlistIndex
	if settings.Allowlist.Enabled {
		if len(settings.Allowlist.Entries) > 0 {
			index.entries = make(map[string]struct{}, len(settings.Allowlist.Entries))
			for _, entry := range settings.Allowlist.Entries {
				if entry == "" {
					continue
				}
				index.entries[entry] = struct{}{}
			}
		}
		if len(settings.Allowlist.Patterns) > 0 {
			index.patterns = make([]string, 0, len(settings.Allowlist.Patterns))
			for _, pattern := range settings.Allowlist.Patterns {
				if pattern == "" || !strings.ContainsRune(pattern, '*') || strings.Trim(pattern, "*") == "" {
					continue
				}
				index.patterns = append(index.patterns, pattern)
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

type allowlistMatchKind string

const (
	allowlistMatchNone     allowlistMatchKind = ""
	allowlistMatchExact    allowlistMatchKind = "exact"
	allowlistMatchWildcard allowlistMatchKind = "wildcard"
)

func (a allowlistIndex) allowsExact(value string) bool {
	if len(a.entries) == 0 {
		return false
	}
	_, ok := a.entries[value]
	return ok
}

// matchValue 依次检查精确字面量与通配模式，返回命中类型（精确优先于通配）。
func (a allowlistIndex) matchValue(value string) allowlistMatchKind {
	if a.allowsExact(value) {
		return allowlistMatchExact
	}
	for _, pattern := range a.patterns {
		if matchAllowlistWildcard(pattern, value) {
			return allowlistMatchWildcard
		}
	}
	return allowlistMatchNone
}

// allows 判断精确字面量或显式通配模式是否命中放行列表（用于已识别的命中子串）。
func (a allowlistIndex) allows(value string) bool {
	return a.matchValue(value) != allowlistMatchNone
}

// matchAllowlistWildcard 首尾按字面量锚定。中间片段两侧都是 '*'，取最早的匹配即可给后续片段留下最长的可用文本。
func matchAllowlistWildcard(pattern, value string) bool {
	prefix, tail, wildcard := strings.Cut(pattern, "*")
	if !wildcard {
		return pattern == value
	}
	value, ok := strings.CutPrefix(value, prefix)
	if !ok {
		return false
	}
	for {
		part, rest, more := strings.Cut(tail, "*")
		if !more {
			return strings.HasSuffix(value, part)
		}
		_, value, ok = strings.Cut(value, part)
		if !ok {
			return false
		}
		tail = rest
	}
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
