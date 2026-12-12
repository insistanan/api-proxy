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
	entries map[string]struct{}
	tools   map[string]struct{}
}

func buildAllowlistIndex(settings config.ContentSafetyConfig) allowlistIndex {
	var index allowlistIndex
	if settings.Allowlist.Enabled {
		index.entries = make(map[string]struct{}, len(settings.Allowlist.Entries))
		for _, entry := range settings.Allowlist.Entries {
			if entry != "" {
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

// allows 判断精确字符串是否被放行。
func (a allowlistIndex) allows(value string) bool {
	if len(a.entries) == 0 {
		return false
	}
	_, ok := a.entries[value]
	return ok
}

// 自定义规则按检测器给出的原值过滤，内置规则按原文区间过滤；无效区间保留给后续校验。
func filterAllowlistedMatches[T detectedMatch](matches []T, source string, index allowlistIndex, useOriginal bool) []T {
	if len(index.entries) == 0 || len(matches) == 0 {
		return matches
	}
	kept := make([]T, 0, len(matches))
	for _, match := range matches {
		span := redactionMatch(match)
		value := span.Original
		if !useOriginal {
			if span.Start < 0 || span.End > len(source) {
				kept = append(kept, match)
				continue
			}
			value = source[span.Start:span.End]
		}
		if !index.allows(value) {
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
