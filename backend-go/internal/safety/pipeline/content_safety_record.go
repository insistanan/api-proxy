// 内容安全审计记录与脱敏摘要窗口。
package pipeline

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// recordRestoreMiss 使用当前请求的真实协议与关联信息，审计失败显式返回。
func (a *attachedHookPipeline) recordRestoreMiss(ctx context.Context, placeholder string) error {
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
		PromptSnippet:  "mode=restore_miss source=session_mapping\n占位符不在当前请求或会话授权范围内，未恢复原值: " + placeholder,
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
	source, path, text, kind string
	matches                  []sensitive.RedactionMatch
	digest                   segmentDigest
}

func (p *segmentSafetyPass) recordMasks() error {
	for i := range p.maskAudits {
		a := &p.maskAudits[i]
		segment := SafetySegment{Source: a.source, Path: a.path}
		if err := recordSafetyMatches(p.ctx, p.metadata, p.recorder, a.kind, config.ContentSafetyModeMask,
			segment, a.text, a.matches, &a.digest); err != nil {
			return err
		}
	}
	return nil
}

const maxAuditRefsPerEvent = 16

// recordAuditSecretRefs 将阻断或审计命中的原文批量写入独立加密审计表，返回换行分隔的引用串。
// 该引用仅用于管理台按需解密查看，绝不写入 redaction_mappings 或授予会话还原权限。
func recordAuditSecretRefs(ctx context.Context, store *sensitive.MappingStore, matches []sensitive.RedactionMatch) (string, error) {
	if store == nil || len(matches) == 0 {
		return "", nil
	}
	seen := make(map[string]struct{}, min(len(matches), maxAuditRefsPerEvent))
	refs := make([]string, 0, min(len(matches), maxAuditRefsPerEvent))
	for _, match := range matches {
		if match.Original == "" {
			continue
		}
		if _, dup := seen[match.Original]; dup {
			continue
		}
		seen[match.Original] = struct{}{}
		ref, err := store.PutAuditSecret(ctx, match.Original, match.Type)
		if err != nil {
			return "", err
		}
		if ref != "" {
			refs = append(refs, ref)
			if len(refs) >= maxAuditRefsPerEvent {
				break
			}
		}
	}
	return strings.Join(refs, "\n"), nil
}

func collectMaskAuditRefs(vault *sensitive.Vault, matches []sensitive.RedactionMatch) string {
	if vault == nil || len(matches) == 0 {
		return ""
	}
	seen := make(map[string]struct{}, min(len(matches), maxAuditRefsPerEvent))
	refs := make([]string, 0, min(len(matches), maxAuditRefsPerEvent))
	for _, match := range matches {
		ref := vault.AuditPlaceholder(match.Original)
		if ref == "" {
			continue
		}
		if _, dup := seen[ref]; dup {
			continue
		}
		seen[ref] = struct{}{}
		refs = append(refs, ref)
		if len(refs) >= maxAuditRefsPerEvent {
			break
		}
	}
	return strings.Join(refs, "\n")
}

// 同一片段每条规则保留一次命中，审计摘要与映射引用分开处理。
func recordSafetyMatches(ctx context.Context, metadata HookContext, recorder BlockedLogRecorder, blockType, mode string, segment SafetySegment, sourceText string, matches []sensitive.RedactionMatch, digest *segmentDigest) error {
	if len(matches) == 0 || mode == "" || mode == config.ContentSafetyModeBlock {
		return nil
	}
	if recorder == nil {
		if mode == config.ContentSafetyModeAudit {
			return fmt.Errorf("内容安全审计模式未配置记录器")
		}
		return nil
	}
	ruleOrder := make([]string, 0, len(matches))
	ruleGroups := make(map[string][]sensitive.RedactionMatch, len(matches))
	for _, detected := range matches {
		if _, exists := ruleGroups[detected.Rule]; !exists {
			ruleOrder = append(ruleOrder, detected.Rule)
		}
		ruleGroups[detected.Rule] = append(ruleGroups[detected.Rule], detected)
	}
	contentHash := digest.hash(sourceText)
	var safeContext string
	contextPrepared := false
	for _, rule := range ruleOrder {
		group := ruleGroups[rule]
		hit := detectionHit(group[0], blockType)
		eventKey := fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%s\x00%x", blockType, mode, segment.Source, segment.Path, hit.rule, contentHash)
		if metadata.safetyEventSeen(eventKey) {
			continue
		}
		// 先去重，再为确实需要落库的事件扫描并隐藏上下文中的凭据。
		if !contextPrepared {
			if snapshot := metadata.preRequestSnapshot; snapshot != nil {
				ranges := snapshot.memo.find('a', "", sourceText, 0, digest, func() []sensitive.RedactionMatch {
					return sensitive.AuditCredentialRanges(sourceText)
				})
				var err error
				safeContext, err = sensitive.RedactAuditContextRanges(sourceText, ranges)
				if err != nil {
					return err
				}
			} else {
				safeContext = sensitive.RedactAuditContext(sourceText)
			}
			contextPrepared = true
		}
		var ref string
		if mode == config.ContentSafetyModeMask && metadata.auditBatch != nil {
			ref = collectMaskAuditRefs(metadata.redactionVault, group)
			if blockType == sensitive.BlockTypeSensitiveInfo {
				hit.reveal = "[个人信息已脱敏]"
			}
		} else {
			var err error
			ref, err = recordAuditSecretRefs(ctx, metadata.auditStore, group)
			if err != nil {
				return fmt.Errorf("写入内容安全%s原文引用失败: %w", mode, err)
			}
		}
		if err := recordSafetyEvent(ctx, metadata, recorder, eventKey, sensitive.BlockedLog{
			APIType:        metadata.APIType,
			BlockType:      blockType,
			RuleName:       hit.rule,
			ContentDigest:  contentHash,
			MaskRef:        ref,
			PromptSnippet:  fmt.Sprintf("mode=%s source=%s path=%s\n%s", mode, segment.Source, segment.Path, safetySnippetWindowRedacted(safeContext, hit)),
			ChannelName:    metadata.ChannelName,
			Model:          metadata.Model,
			RequestID:      metadata.RequestID,
			ConversationID: metadata.ConversationID,
		}); err != nil {
			return fmt.Errorf("写入内容安全%s记录失败: %w", mode, err)
		}
	}
	return nil
}

// recordWhitelistAllowed 写入一条 whitelist 审计事件，让拦截记录页能看见"已放行"
// 的条目。同请求内同工具名 + 同路径去重，避免刷屏。片段展示工具输出的段首窗口，
// 该内容是管理员通过白名单认可的工具输出，直接展示原文。
func recordWhitelistAllowed(ctx context.Context, metadata HookContext, recorder BlockedLogRecorder, segment SafetySegment) error {
	if recorder == nil || metadata.eventDeduper == nil {
		return nil
	}
	toolName := strings.TrimSpace(segment.ToolName)
	if toolName == "" {
		return nil
	}
	eventKey := fmt.Sprintf("%s\x00%s\x00%s\x00%s", sensitive.BlockTypeWhitelist, segment.Source, segment.Path, toolName)
	if metadata.safetyEventSeen(eventKey) {
		return nil
	}
	if err := recordSafetyEvent(ctx, metadata, recorder, eventKey, sensitive.BlockedLog{
		APIType:        metadata.APIType,
		BlockType:      sensitive.BlockTypeWhitelist,
		RuleName:       toolName,
		PromptSnippet:  whitelistSnippet(segment),
		ChannelName:    metadata.ChannelName,
		Model:          metadata.Model,
		RequestID:      metadata.RequestID,
		ConversationID: metadata.ConversationID,
	}); err != nil {
		return fmt.Errorf("写入白名单放行记录失败: %w", err)
	}
	return nil
}

// safetyHit 表示检测器返回的单个命中。Start/End 是原始片段文本
// （sourceText，掩码改写之前）的字节偏移，End 不包含在命中范围内。
// reveal 是写入拦截记录时该命中位置展示的内容：敏感词与个人信息按
// 管理员决策显示明文，凭据只显示规则名，明文绝不落库。
type safetyHit struct {
	rule   string
	start  int
	end    int
	reveal string
}

// safetySnippetWindowRunes 是命中上下文窗口在命中位置前后各取的字符数。
const safetySnippetWindowRunes = 60

// safetySnippetWindow 从 sourceText 截取以命中位置为中心的上下文窗口，
// 窗口内命中区间替换为 hit.reveal。偏移按 rune 对齐，避免截断多字节字符。
func safetySnippetWindow(sourceText string, hit safetyHit) string {
	return safetySnippetWindowRedacted(sensitive.RedactAuditContext(sourceText), hit)
}

func safetySnippetWindowRedacted(sourceText string, hit safetyHit) string {
	reveal := sensitive.RedactAuditText(hit.reveal)
	if hit.start < 0 || hit.end > len(sourceText) || hit.start >= hit.end {
		return reveal
	}
	windowStart, windowEnd := hit.start, hit.end
	for count := 0; count < safetySnippetWindowRunes && windowStart > 0; count++ {
		_, size := utf8.DecodeLastRuneInString(sourceText[:windowStart])
		windowStart -= size
	}
	for count := 0; count < safetySnippetWindowRunes && windowEnd < len(sourceText); count++ {
		_, size := utf8.DecodeRuneInString(sourceText[windowEnd:])
		windowEnd += size
	}
	var builder strings.Builder
	if windowStart > 0 {
		builder.WriteString("...")
	}
	builder.WriteString(sourceText[windowStart:hit.start])
	builder.WriteString(reveal)
	builder.WriteString(sourceText[hit.end:windowEnd])
	if windowEnd < len(sourceText) {
		builder.WriteString("...")
	}
	return builder.String()
}

// safetyHitSnippet 生成拦截记录的命中片段：第一行保留既有元数据
// （mode/source/path），第二行是命中上下文窗口，便于在拦截记录页
// 直接看到具体命中的内容。
func safetyHitSnippet(mode string, segment SafetySegment, sourceText string, hit safetyHit) string {
	return fmt.Sprintf("mode=%s source=%s path=%s\n%s",
		mode, segment.Source, segment.Path, safetySnippetWindow(sourceText, hit))
}

// knownImmutableSnippet 只记录位置与命中类型：原值位于无法改写的片段中，不能写入记录。
func knownImmutableSnippet(segment SafetySegment, original, masked string) string {
	location := "不可改写的内容"
	if segment.Signed {
		location = "带签名的内容"
	}
	return fmt.Sprintf("mode=block source=%s path=%s\n会话中已脱敏的值出现在%s中，无法替换为占位符: %s",
		segment.Source, segment.Path, location, strings.Join(sensitive.AddedPlaceholderTypes(original, masked), ", "))
}

// whitelistSnippetWindowRunes 是白名单放行事件展示工具输出段首的字符数。
const whitelistSnippetWindowRunes = 120

// whitelistSnippet 生成白名单放行事件片段：元数据行 + 工具输出段首窗口。
func whitelistSnippet(segment SafetySegment) string {
	text := sensitive.RedactAuditText(segment.Text)
	window := text
	count := 0
	for index := range text {
		if count == whitelistSnippetWindowRunes {
			window = text[:index]
			break
		}
		count++
	}
	return fmt.Sprintf("mode=allow source=%s path=%s\n%s", segment.Source, segment.Path, window)
}
