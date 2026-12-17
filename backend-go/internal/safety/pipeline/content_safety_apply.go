// 内容安全片段检测与脱敏应用；白名单与检测规则的顺序保持一致。
package pipeline

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

// segmentSafetyPass 承载一轮分段检测的共享状态。
// 逐段处理拆为：放行判定 → 敏感词 → 凭据 → 个人信息 → 自定义规则 →
// 未分类来源末尾校验，每步一个方法，主循环只做编排。
type segmentSafetyPass struct {
	ctx        context.Context
	metadata   HookContext
	snapshot   *contentSafetySnapshot
	recorder   BlockedLogRecorder
	vault      *sensitive.Vault
	skipped    []bool
	digests    []segmentDigest
	matches    []sensitive.RedactionMatch
	digest     segmentDigest
	batch      sensitive.MaskBatch
	maskAudits []maskAudit
}

// applyContentSafetySegments 对提取出的文本片段依次执行敏感词、凭据、
// 敏感信息与自定义规则检测，按配置 mask/block/audit 模式改写或拦截。
// segmentsPreReserved 表示段文本已被调用方整体登记过占位符冲突保护
// （JSON 路径的 hook.Run 对完整请求体做过一次全量 ReserveText，段文本是
// 请求体的子串，逐段重复扫描纯属性能浪费）；multipart 路径没有全量前置，
// 必须由本函数逐段登记。
func applyContentSafetySegments(
	ctx context.Context,
	metadata HookContext,
	segments []SafetySegment,
	snapshot *contentSafetySnapshot,
	recorder BlockedLogRecorder,
	segmentsPreReserved bool,
) (changed bool, resultErr error) {
	redactionEnabled := reversibleRedactionEnabled(snapshot.settings)
	metadata.preRequestSnapshot = snapshot
	if recorder != nil {
		metadata.auditBatch = &safetyAuditBatch{recorder: recorder, deduper: metadata.eventDeduper}
		defer func() {
			if err := metadata.auditBatch.flush(ctx); err != nil && !errors.Is(resultErr, err) {
				resultErr = errors.Join(resultErr, fmt.Errorf("提交请求安全审计失败: %w", err))
			}
		}()
	}
	pass := newSegmentSafetyPass(ctx, metadata, segments, snapshot, recorder)
	if recorder != nil && redactionEnabled {
		// 先生成映射，再写入审计批次。后续片段阻断时，仍记录之前的命中。
		defer func() {
			if err := pass.recordMasks(); err != nil {
				resultErr = errors.Join(resultErr, err)
			}
		}()
	}

	if redactionEnabled {
		// JSON 转义可能把占位符隐藏在原始字节中，解码后的文本仍需冲突登记。
		for index := range segments {
			text := segments[index].Original
			if !segmentsPreReserved || strings.Contains(text, "MASKED_") {
				pass.vault.ReserveText(text)
			}
		}
		if err := pass.vault.Err(); err != nil {
			return false, err
		}
	}

	for index := range segments {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if err := pass.processSegment(&segments[index], index); err != nil {
			return false, err
		}
	}
	if err := pass.batch.Prepare(pass.vault); err != nil {
		return false, err
	}
	if redactionEnabled {
		if err := pass.applyKnownMask(segments); err != nil {
			return false, err
		}
	}
	changed, err := commitChanges(segments)
	if err != nil {
		return false, err
	}
	return changed, pass.vault.CommitScope()
}

func newSegmentSafetyPass(
	ctx context.Context,
	metadata HookContext,
	segments []SafetySegment,
	snapshot *contentSafetySnapshot,
	recorder BlockedLogRecorder,
) *segmentSafetyPass {
	vault := metadata.redactionVault
	if vault == nil {
		vault = sensitive.NewVaultWithContext(ctx)
	}
	return &segmentSafetyPass{
		ctx:      ctx,
		metadata: metadata,
		snapshot: snapshot,
		recorder: recorder,
		vault:    vault,
		skipped:  make([]bool, len(segments)),
		digests:  make([]segmentDigest, len(segments)),
	}
}

// processSegment 对单个片段执行全部检测维度；index 用于记录放行状态。
func (p *segmentSafetyPass) processSegment(segment *SafetySegment, index int) error {
	// 白名单放行：命中工具名的 tool_result / tool_argument 跳过全部检测维度，
	// 并记录一条 whitelist 审计事件，让拦截记录页可见"已放行"的条目。
	// 放行字面量（整段相等）：segment 文本与某条目完全相等时同样跳过全部
	// 检测维度，覆盖"整个字段就是 localhost 这类值"的最常见场景。
	skipped, err := p.trySkipSegment(segment)
	if err != nil {
		return err
	}
	if skipped {
		p.skipped[index] = true
		return nil
	}

	p.digest = segmentDigest{}
	p.matches = p.matches[:0]
	if err := p.blockSensitiveWords(segment); err != nil {
		return err
	}
	if err := p.applyCredentialMatches(segment); err != nil {
		return err
	}
	infoChecked, err := p.applyInfoMatches(segment)
	if err != nil {
		return err
	}
	if err := p.applyCustomMatches(segment); err != nil {
		return err
	}
	p.digests[index] = p.digest
	if infoChecked && len(p.matches) > 0 {
		return p.batch.Add(p.vault, segment.Text, p.matches)
	}
	if err := p.maskSegment(segment); err != nil {
		return err
	}
	return p.verifyUnclassifiedRemnants(segment, infoChecked)
}

// trySkipSegment 判定工具白名单与整段精确放行，命中时只登记审计。
// 优先级：工具白名单 > 整段精确放行；通配模式只过滤具体检测命中区间，不整段跳过，
// 避免类似 `*@example.com` 的宽泛模式绕过同段内的其他真实敏感信息。
func (p *segmentSafetyPass) trySkipSegment(segment *SafetySegment) (bool, error) {
	tool := p.snapshot.allow.allowsTool(segment)
	if !tool && !p.snapshot.allow.allowsExact(segment.Text) {
		return false, nil
	}
	return true, recordAllowed(p.ctx, p.metadata, p.recorder, segment, sensitive.BlockedLogStageRequest, tool)
}

// blockSensitiveWords 对 user/system 来源执行敏感词拦截。
func (p *segmentSafetyPass) blockSensitiveWords(segment *SafetySegment) error {
	if segment.Source != safetySourceUser && segment.Source != safetySourceSystem {
		return nil
	}
	if match, ok := p.snapshot.words.FindFirst(segment.Text); ok {
		return &ContentSafetyError{
			BlockType: sensitive.BlockTypeSensitiveWord,
			RuleName:  string(match.Category),
			Stage:     sensitive.BlockedLogStageRequest,
			Snippet:   safetySnippet("block", segment, "命中敏感词，原文已隐藏"),
		}
	}
	return nil
}

// 各检测器读取同一份原文，统一经过放行、不可变片段检查、区间收集和审计。
func (p *segmentSafetyPass) applyCredentialMatches(segment *SafetySegment) error {
	return p.applyDetection(segment, sensitive.BlockTypeCredential, p.snapshot.credentialMatches(segment.Field, segment.Text, &p.digest))
}

func (p *segmentSafetyPass) applyInfoMatches(segment *SafetySegment) (bool, error) {
	switch segment.Source {
	case safetySourceUser, safetySourceSystem, safetySourceAssistant, safetySourceToolResult, safetySourceToolArgument:
		return true, p.applyDetection(segment, sensitive.BlockTypeSensitiveInfo, p.snapshot.infoMatches(segment.Field, segment.Text, &p.digest))
	default:
		return false, nil
	}
}

func (p *segmentSafetyPass) applyCustomMatches(segment *SafetySegment) error {
	if !reversibleRedactionEnabled(p.snapshot.settings) || p.snapshot.custom == nil || !p.snapshot.custom.Enabled() {
		return nil
	}
	return p.applyDetection(segment, sensitive.BlockTypeCustomRule, p.snapshot.customMatches(segment.Text, &p.digest))
}

func (p *segmentSafetyPass) applyDetection(segment *SafetySegment, kind string, matches []sensitive.RedactionMatch) error {
	custom := kind == sensitive.BlockTypeCustomRule
	matches = filterAllowlistedMatches(matches, segment.Text, p.snapshot.allow)
	if len(matches) == 0 {
		return nil
	}
	mode := p.snapshot.settings.SensitiveData.Mode
	if custom {
		mode = config.ContentSafetyModeMask
	}
	if mode == config.ContentSafetyModeBlock || mode == config.ContentSafetyModeMask && (!segment.Mutable || segment.Signed) {
		return blockSafetyMatches(p.ctx, p.metadata, segment, matches, kind, mode, sensitive.BlockedLogStageRequest)
	}
	if mode == config.ContentSafetyModeMask {
		p.matches = append(p.matches, matches...)
		if p.recorder != nil {
			p.maskAudits = append(p.maskAudits, maskAudit{
				segment: segment, kind: kind, matches: matches, digest: p.digest.hash(segment.Text),
			})
		}
		return nil
	}
	outcome := safetyDisposition{mode, sensitive.BlockedLogStageRequest, sensitive.BlockedLogActionAudited}
	return recordSafetyMatches(p.ctx, p.metadata, p.recorder, kind, outcome, segment, matches, p.digest.hash(segment.Text))
}

// maskSegment 统一生成映射；各规则的审计仍使用合并前的原文与偏移。
func (p *segmentSafetyPass) maskSegment(segment *SafetySegment) error {
	if len(p.matches) == 0 {
		return nil
	}
	masked, err := p.vault.MaskOverlapping(segment.Text, p.matches)
	if err != nil {
		return err
	}
	if masked != segment.Text {
		segment.Text = masked
		segment.Changed = true
	}
	return nil
}

// verifyUnclassifiedRemnants 对未分类来源做末尾校验：这些片段没有经过前面的
// 个人信息检测，保留原有校验；已改写片段不再复检，避免重复扫描。
// 校验同样过放行字面量过滤：被放行的值（如 localhost）本来就应留在文本里，
// 不能被此处误报为命中。
func (p *segmentSafetyPass) verifyUnclassifiedRemnants(segment *SafetySegment, infoChecked bool) error {
	if !reversibleRedactionEnabled(p.snapshot.settings) || infoChecked {
		return nil
	}
	if matches := p.snapshot.credential.FindAll(segment.Text); len(matches) > 0 {
		matches = filterAllowlistedMatches(matches, segment.Text, p.snapshot.allow)
		if len(matches) > 0 {
			return fmt.Errorf("凭据脱敏后仍命中规则 %q", matches[0].Rule)
		}
	}
	if matches := p.snapshot.info.FindAll(segment.Text); len(matches) > 0 {
		matches = filterAllowlistedMatches(matches, segment.Text, p.snapshot.allow)
		if len(matches) > 0 {
			return fmt.Errorf("敏感信息脱敏后仍命中规则 %q", matches[0].Rule)
		}
	}
	return nil
}

// applyKnownMask 全部检测结束后再覆盖已知原值，包含出现在较早片段和不同
// 语境的同值。仅当本轮未产生任何新映射（Vault 仍只读共享同一会话快照）时，
// 允许借助 knownCleanMemo 跳过历史无命中片段；一旦会话映射变化快照 ID 立即改变。
func (p *segmentSafetyPass) applyKnownMask(segments []SafetySegment) error {
	if err := p.vault.Err(); err != nil {
		return err
	}
	snapshotID := p.vault.KnownSnapshotID()
	for index := range segments {
		segment := &segments[index]
		if p.skipped[index] {
			continue
		}
		if snapshotID != 0 && segment.Text == segment.Original && p.snapshot.knownClean.isClean(snapshotID, segment.Original, &p.digests[index]) {
			continue
		}
		masked := p.vault.MaskKnown(segment.Original)
		if err := p.vault.ValidateRequestPlaceholders(masked); err != nil {
			return err
		}
		// 嵌入标识符扩展可能在 MaskKnown 内新增完整映射并解除只读快照绑定；
		// 仅在实际发生替换的路径刷新一次快照 ID，保持未命中热路径零额外加锁。
		if snapshotID != 0 && masked != segment.Original {
			snapshotID = p.vault.KnownSnapshotID()
		}
		if masked == segment.Text {
			if snapshotID != 0 && masked == segment.Original {
				p.snapshot.knownClean.markClean(snapshotID, segment.Original, &p.digests[index])
			}
			continue
		}
		if !segment.Mutable || segment.Signed {
			var tokens []string
			if p.metadata.auditStore != nil {
				tokens = sensitive.AddedPlaceholders(segment.Original, masked)
			}
			return &ContentSafetyError{
				BlockType:        sensitive.BlockTypeSensitiveInfo,
				RuleName:         "known_sensitive_immutable",
				Stage:            sensitive.BlockedLogStageRequest,
				ConfigMode:       p.snapshot.settings.SensitiveData.Mode,
				Snippet:          knownImmutableSnippet(*segment, segment.Original, masked),
				MaskRef:          strings.Join(tokens[:min(len(tokens), sensitive.MaxAuditRefsPerEvent)], "\n"),
				MaskRefTruncated: len(tokens) > sensitive.MaxAuditRefsPerEvent,
			}
		}
		segment.Text = masked
		segment.Changed = masked != segment.Original
	}
	return nil
}

// 容器提交挂在最后一个子片段上，只要其覆盖范围内有实际改写就要执行。
func commitChanges(segments []SafetySegment) (bool, error) {
	lastChange := -1
	for index := range segments {
		segment := &segments[index]
		if segment.Changed {
			if !segment.Mutable || segment.Signed || segment.replace == nil {
				return false, fmt.Errorf("无法写入不可变的内容安全片段")
			}
			segment.replace(segment.Text)
			lastChange = index
		}
		for _, commit := range segment.commits {
			if lastChange >= commit.start {
				if err := commit.write(); err != nil {
					return false, err
				}
			}
		}
	}
	return lastChange >= 0, nil
}

func blockSafetyMatches(ctx context.Context, metadata HookContext, segment *SafetySegment, matches []sensitive.RedactionMatch, kind, mode, stage string) error {
	blocked := &ContentSafetyError{
		BlockType: kind, RuleName: matches[0].Rule, ConfigMode: mode, Stage: stage,
		Snippet: safetySnippet("block", segment, fmt.Sprintf("命中 %d 处，原文已隐藏", len(matches))),
	}
	ref, truncated, err := collectAuditRefs(ctx, metadata, sensitive.BlockedLogActionBlocked, matches)
	if err != nil {
		auditErr := fmt.Errorf("记录拦截原文审计引用失败: %w", err)
		log.Printf("[ContentSafety] %v", auditErr)
		return errors.Join(blocked, auditErr)
	}
	blocked.MaskRef, blocked.MaskRefTruncated = ref, truncated
	return blocked
}
