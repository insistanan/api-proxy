// 内容安全审计。普通摘要只保留结构位置和规则信息，原值仅经关联引用查看。
package pipeline

import (
	"context"
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func (a *attachedHookPipeline) recordRestoreMiss(ctx context.Context, _ string) error {
	recorder := a.pipeline.blockedLogRecorder
	if recorder == nil {
		return fmt.Errorf("持久脱敏还原未命中，但未配置审计记录器")
	}
	metadata := a.currentMetadata()
	ctx, cancel := context.WithTimeout(ctx, gateStoreTimeout)
	defer cancel()
	if _, err := recorder.Record(ctx, sensitive.BlockedLog{
		APIType:        metadata.APIType,
		BlockType:      sensitive.BlockTypeRestoreMiss,
		RuleName:       "restore_miss",
		Stage:          sensitive.BlockedLogStageResponse,
		ActualAction:   sensitive.BlockedLogActionAudited,
		PromptSnippet:  "mode=restore_miss source=session_mapping\n占位符不在当前请求或会话授权范围内，未恢复原值",
		ChannelName:    metadata.ChannelName,
		Model:          metadata.Model,
		RequestID:      metadata.RequestID,
		ConversationID: metadata.ConversationID,
	}); err != nil {
		return err
	}
	if metadata.ConversationID == "" {
		metadata.eventDeduper.markUnassigned()
	}
	return nil
}

type maskAudit struct {
	segment *SafetySegment
	kind    string
	matches []sensitive.RedactionMatch
	digest  [32]byte
}

type safetyDisposition struct {
	mode, stage, action string
}

func (p *segmentSafetyPass) recordMasks() error {
	for _, a := range p.maskAudits {
		// 后续片段可能在批量登记前阻断，不能把待执行的替换记成已脱敏。
		action := sensitive.BlockedLogActionUnmodified
		if a.segment.Changed {
			action = sensitive.BlockedLogActionMasked
		}
		outcome := safetyDisposition{config.ContentSafetyModeMask, sensitive.BlockedLogStageRequest, action}
		if err := recordSafetyMatches(p.ctx, p.metadata, p.recorder, a.kind, outcome, a.segment, a.matches, a.digest); err != nil {
			return err
		}
	}
	return nil
}

// 先按原值去重，见到第 17 个可关联值才标记截断。独立审计不为超限项写密文。
func collectAuditRefs(ctx context.Context, metadata HookContext, action string, matches []sensitive.RedactionMatch) (string, bool, error) {
	if action == sensitive.BlockedLogActionUnmodified || metadata.auditStore == nil {
		return "", false, nil
	}
	seen := make(map[string]struct{}, min(len(matches), sensitive.MaxAuditRefsPerEvent))
	refs := make([]string, 0, min(len(matches), sensitive.MaxAuditRefsPerEvent))
	for _, match := range matches {
		if match.Original == "" {
			continue
		}
		if _, dup := seen[match.Original]; dup {
			continue
		}
		var ref string
		if action == sensitive.BlockedLogActionMasked {
			ref = metadata.redactionVault.AuditPlaceholder(match.Original)
			if ref == "" {
				continue
			}
		}
		if len(refs) == sensitive.MaxAuditRefsPerEvent {
			return strings.Join(refs, "\n"), true, nil
		}
		if action != sensitive.BlockedLogActionMasked {
			var err error
			ref, err = metadata.auditStore.PutAuditSecret(ctx, match.Original, match.Type)
			if err != nil {
				return "", false, err
			}
		}
		seen[match.Original] = struct{}{}
		refs = append(refs, ref)
	}
	return strings.Join(refs, "\n"), false, nil
}

// 同一片段每条规则保留一次命中。请求内去重和跨请求聚合均使用原始位置及正文摘要。
func recordSafetyMatches(ctx context.Context, metadata HookContext, recorder BlockedLogRecorder, blockType string, outcome safetyDisposition, segment *SafetySegment, matches []sensitive.RedactionMatch, digest [32]byte) error {
	if recorder == nil {
		if outcome.mode == config.ContentSafetyModeAudit {
			return fmt.Errorf("内容安全审计模式未配置记录器")
		}
		return nil
	}
	var ruleOrder []string
	ruleGroups := make(map[string][]sensitive.RedactionMatch)
	for _, detected := range matches {
		if _, exists := ruleGroups[detected.Rule]; !exists {
			ruleOrder = append(ruleOrder, detected.Rule)
		}
		ruleGroups[detected.Rule] = append(ruleGroups[detected.Rule], detected)
	}
	for _, rule := range ruleOrder {
		group := ruleGroups[rule]
		key := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%q\x00%q\x00%x", blockType, outcome.mode, outcome.stage, outcome.action, segment.Source, segment.Path, rule, digest)
		if metadata.safetyEventSeen(key) {
			continue
		}
		ref, truncated, err := collectAuditRefs(ctx, metadata, outcome.action, group)
		if err != nil {
			return fmt.Errorf("写入内容安全原文引用失败: %w", err)
		}
		entry := sensitive.BlockedLog{
			APIType:          metadata.APIType,
			BlockType:        blockType,
			RuleName:         rule,
			ConfigMode:       outcome.mode,
			Stage:            outcome.stage,
			ActualAction:     outcome.action,
			Source:           segment.Source,
			Path:             segment.Path,
			ContentDigest:    digest,
			MaskRef:          ref,
			MaskRefKind:      sensitive.RevealRefKind(ref),
			MaskRefTruncated: truncated,
			PromptSnippet:    safetySnippet(outcome.mode, segment, fmt.Sprintf("命中 %d 处，原文已隐藏", len(group))),
			ChannelName:      metadata.ChannelName,
			Model:            metadata.Model,
			RequestID:        metadata.RequestID,
			ConversationID:   metadata.ConversationID,
		}
		if err := recordSafetyEvent(ctx, metadata, recorder, key, entry); err != nil {
			return fmt.Errorf("写入内容安全记录失败: %w", err)
		}
	}
	return nil
}

// 工具白名单先于精确值判断。两类跳过均不扫描正文，也不将正文放进摘要。
func recordAllowed(ctx context.Context, metadata HookContext, recorder BlockedLogRecorder, segment *SafetySegment, stage string, tool bool) error {
	if recorder == nil {
		return nil
	}
	kind, rule, mode := sensitive.BlockTypeAllowlist, "allowlist_exact", "allowlist"
	reason := "整段文本与精确放行值相等，已跳过检测"
	if tool {
		kind, rule, mode = sensitive.BlockTypeWhitelist, strings.TrimSpace(segment.ToolName), "allow"
		reason = "工具名命中白名单，已跳过检测"
	}
	key := fmt.Sprintf("%s\x00%s\x00%s\x00%q\x00%q", kind, stage, segment.Source, segment.Path, rule)
	if !tool {
		key += fmt.Sprintf("\x00%x", sha256String(segment.Text))
	}
	if metadata.safetyEventSeen(key) {
		return nil
	}
	return recordSafetyEvent(ctx, metadata, recorder, key, sensitive.BlockedLog{
		APIType:        metadata.APIType,
		BlockType:      kind,
		RuleName:       rule,
		Stage:          stage,
		ActualAction:   sensitive.BlockedLogActionAllowed,
		PromptSnippet:  safetySnippet(mode, segment, reason),
		ChannelName:    metadata.ChannelName,
		Model:          metadata.Model,
		RequestID:      metadata.RequestID,
		ConversationID: metadata.ConversationID,
	})
}

func safetySnippet(mode string, segment *SafetySegment, summary string) string {
	path := segment.Path
	if segment.privatePath || len(path) > 256 {
		path = "[字段已隐藏]"
	}
	return fmt.Sprintf("mode=%s source=%s path=%s\n%s", mode, segment.Source, path, summary)
}

func knownImmutableSnippet(segment SafetySegment, original, masked string) string {
	location := "不可改写的内容"
	if segment.Signed {
		location = "带签名的内容"
	}
	return safetySnippet("block", &segment, fmt.Sprintf("会话中已脱敏的值出现在%s中，无法替换为占位符: %s",
		location, strings.Join(sensitive.AddedPlaceholderTypes(original, masked), ", ")))
}
