// 内容安全片段检测与脱敏应用；白名单与检测规则的顺序保持一致。
package pipeline

import (
	"context"
	"errors"
	"fmt"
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
	prompts    *[]string
	skipped    []bool
	matches    []sensitive.RedactionMatch
	changed    bool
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
	prompts *[]string,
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
	pass := newSegmentSafetyPass(ctx, metadata, segments, snapshot, recorder, prompts)
	if recorder != nil && redactionEnabled {
		// 先生成映射，再写入审计批次。后续片段阻断时，仍记录之前的命中。
		defer func() {
			if err := pass.recordMasks(); err != nil {
				resultErr = errors.Join(resultErr, err)
			}
		}()
	}

	var originals []string
	if redactionEnabled {
		originals = make([]string, len(segments))
		// JSON 转义可能把占位符隐藏在原始字节中，解码后的文本仍需冲突登记。
		for index := range segments {
			originals[index] = segments[index].Text
			if !segmentsPreReserved || strings.Contains(segments[index].Text, "MASKED_") {
				pass.vault.ReserveText(segments[index].Text)
			}
		}
		if err := pass.vault.Err(); err != nil {
			return false, err
		}
	}

	for index := range segments {
		if err := ctx.Err(); err != nil {
			return pass.changed, err
		}
		if err := pass.processSegment(&segments[index], index); err != nil {
			return pass.changed, err
		}
	}
	if err := pass.batch.Prepare(pass.vault); err != nil {
		return pass.changed, err
	}
	if err := pass.applyKnownMask(segments, originals, redactionEnabled); err != nil {
		return pass.changed, err
	}
	if err := pass.commitChanges(segments); err != nil {
		return pass.changed, err
	}
	return pass.changed, pass.vault.CommitScope()
}

func newSegmentSafetyPass(
	ctx context.Context,
	metadata HookContext,
	segments []SafetySegment,
	snapshot *contentSafetySnapshot,
	recorder BlockedLogRecorder,
	prompts *[]string,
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
		prompts:  prompts,
		skipped:  make([]bool, len(segments)),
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
	if infoChecked && len(p.matches) > 0 {
		if err := p.batch.Add(p.vault, segment.Text, p.matches); err != nil {
			return err
		}
		p.changed = true
		return nil
	}
	if err := p.maskSegment(segment); err != nil {
		return err
	}
	return p.verifyUnclassifiedRemnants(segment, infoChecked)
}

// trySkipSegment 判定白名单与放行字面量；命中时登记审计并回写原文。
func (p *segmentSafetyPass) trySkipSegment(segment *SafetySegment) (bool, error) {
	switch {
	case p.snapshot.allow.allowsTool(segment):
		if err := recordWhitelistAllowed(p.ctx, p.metadata, p.recorder, *segment); err != nil {
			return false, err
		}
	case p.snapshot.allow.allows(segment.Text):
		if err := recordAllowlistAllowed(p.ctx, p.metadata, p.recorder, *segment); err != nil {
			return false, err
		}
	default:
		return false, nil
	}
	if segment.Mutable && segment.Text != "" {
		segment.replace(segment.Text)
	}
	return true, nil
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
			Snippet: safetyHitSnippet("block", *segment, segment.Text, safetyHit{
				rule:   string(match.Category),
				start:  match.Start,
				end:    match.End,
				reveal: match.Word,
			}),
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
	matches = filterAllowlistedMatches(matches, segment.Text, p.snapshot.allow, custom)
	if len(matches) == 0 {
		return nil
	}
	mode := p.snapshot.settings.SensitiveData.Mode
	if custom {
		mode = config.ContentSafetyModeMask
	}
	if mode == config.ContentSafetyModeBlock || mode == config.ContentSafetyModeMask && (!segment.Mutable || segment.Signed) {
		safetyErr := &ContentSafetyError{BlockType: kind, RuleName: matches[0].Rule}
		if !custom {
			safetyErr.Snippet = safetyHitSnippet("block", *segment, segment.Text, detectionHit(matches[0], kind))
		}
		return safetyErr
	}
	if mode == config.ContentSafetyModeMask {
		p.matches = append(p.matches, matches...)
		if p.recorder != nil {
			p.digest.hash(segment.Text)
			p.maskAudits = append(p.maskAudits, maskAudit{
				source: segment.Source, path: segment.Path, text: segment.Text, kind: kind,
				matches: matches, digest: p.digest,
			})
		}
		return nil
	}
	return recordSafetyMatches(p.ctx, p.metadata, p.recorder, kind, mode, *segment, segment.Text, matches, &p.digest)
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
	segment.Text = masked
	p.changed = true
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
		matches = filterAllowlistedMatches(matches, segment.Text, p.snapshot.allow, false)
		if len(matches) > 0 {
			return fmt.Errorf("凭据脱敏后仍命中规则 %q", matches[0].Rule)
		}
	}
	if matches := p.snapshot.info.FindAll(segment.Text); len(matches) > 0 {
		matches = filterAllowlistedMatches(matches, segment.Text, p.snapshot.allow, false)
		if len(matches) > 0 {
			return fmt.Errorf("敏感信息脱敏后仍命中规则 %q", matches[0].Rule)
		}
	}
	return nil
}

// applyKnownMask 全部检测结束后再覆盖已知原值，包含出现在较早片段和不同
// 语境的同值。此步骤不缓存，后续轮次新识别出的秘密也必须重新保护旧历史。
// 随后回写可变片段并收集 user/system 提示词。
func (p *segmentSafetyPass) applyKnownMask(segments []SafetySegment, originals []string, redactionEnabled bool) error {
	if redactionEnabled {
		for index := range segments {
			segment := &segments[index]
			if p.skipped[index] {
				continue
			}
			masked := p.vault.MaskKnown(originals[index])
			if err := p.vault.ValidateRequestPlaceholders(masked); err != nil {
				return err
			}
			if masked == segment.Text {
				continue
			}
			if !segment.Mutable || segment.Signed {
				return &ContentSafetyError{
					BlockType: sensitive.BlockTypeSensitiveInfo,
					RuleName:  "known_sensitive_immutable",
					Snippet:   knownImmutableSnippet(*segment, originals[index], masked),
				}
			}
			segment.Text = masked
			p.changed = true
		}
	}
	for index := range segments {
		segment := &segments[index]
		if segment.Mutable && !segment.Signed {
			segment.replace(segment.Text)
		}
		if (segment.Source == safetySourceUser || segment.Source == safetySourceSystem) && strings.TrimSpace(segment.Text) != "" {
			*p.prompts = append(*p.prompts, segment.Text)
		}
	}
	return nil
}

// commitChanges 提交全部已改写片段的写回钩子；带签名的片段不参与。
func (p *segmentSafetyPass) commitChanges(segments []SafetySegment) error {
	if !p.changed {
		return nil
	}
	for _, segment := range segments {
		if segment.Signed {
			continue
		}
		for _, commit := range segment.commits {
			if err := commit(); err != nil {
				return err
			}
		}
	}
	return nil
}

type detectedMatch interface {
	sensitive.CredentialMatch | sensitive.InfoMatch | sensitive.CustomMatch | sensitive.RedactionMatch
}

// 检测器保留自己的输出契约；策略层与缓存只使用共同的脱敏区间。
func redactionMatch[T detectedMatch](match T) sensitive.RedactionMatch {
	switch m := any(match).(type) {
	case sensitive.CredentialMatch:
		return sensitive.RedactionMatch{Type: credentialPlaceholderType(m.Rule), Rule: m.Rule, Original: m.Original, Start: m.Start, End: m.End}
	case sensitive.InfoMatch:
		var kind string
		switch m.Rule {
		case config.SensitiveInfoRulePhone:
			kind = "PHONE"
		case config.SensitiveInfoRuleIDCard:
			kind = "ID_CARD"
		case config.SensitiveInfoRuleEmail:
			kind = "EMAIL"
		case config.SensitiveInfoRuleIPAddress:
			kind = "PRIVATE_IP"
		case config.SensitiveInfoRuleBankCard:
			kind = "BANK_CARD"
		}
		return sensitive.RedactionMatch{Type: kind, Rule: m.Rule, Original: m.Original, Start: m.Start, End: m.End}
	case sensitive.CustomMatch:
		return sensitive.RedactionMatch{Type: m.Type, Rule: m.Rule, Original: m.Original, Start: m.Start, End: m.End}
	case sensitive.RedactionMatch:
		return m
	}
	panic("unreachable detection match type")
}

func redactionMatches[T detectedMatch](matches []T) []sensitive.RedactionMatch {
	result := make([]sensitive.RedactionMatch, 0, len(matches))
	for _, match := range matches {
		result = append(result, redactionMatch(match))
	}
	return result
}

func credentialPlaceholderType(rule string) string {
	switch rule {
	case config.CredentialRuleConnectionString:
		return "CONNECTION_STRING"
	case config.CredentialRulePrivateKey:
		return "PRIVATE_KEY"
	case config.CredentialRuleAPIKey:
		return "API_TOKEN"
	case config.CredentialRuleNamedSecret:
		return "SECRET"
	case config.CredentialRuleHighEntropy:
		return "TOKEN"
	default:
		return "CREDENTIAL"
	}
}

func detectionHit(match sensitive.RedactionMatch, kind string) safetyHit {
	reveal := match.Original
	switch kind {
	case sensitive.BlockTypeCredential:
		reveal = "[凭据已隐藏:" + match.Rule + "]"
	case sensitive.BlockTypeCustomRule:
		reveal = "[自定义规则已脱敏:" + match.Rule + "]"
	}
	return safetyHit{rule: match.Rule, start: match.Start, end: match.End, reveal: reveal}
}
