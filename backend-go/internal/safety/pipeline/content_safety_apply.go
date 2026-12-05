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
	ctx      context.Context
	metadata HookContext
	snapshot *contentSafetySnapshot
	recorder BlockedLogRecorder
	vault    *sensitive.Vault
	prompts  *[]string
	skipped  []bool
	changed  bool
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

	originals := make([]string, len(segments))
	// JSON 转义可能把占位符隐藏在原始字节中，解码后的文本仍需冲突登记。
	for index := range segments {
		originals[index] = segments[index].Text
		if redactionEnabled && (!segmentsPreReserved || strings.Contains(segments[index].Text, "MASKED_")) {
			pass.vault.ReserveText(segments[index].Text)
		}
	}
	if err := pass.vault.Err(); err != nil {
		return false, err
	}

	for index := range segments {
		if err := ctx.Err(); err != nil {
			return pass.changed, err
		}
		if err := pass.processSegment(&segments[index], index); err != nil {
			return pass.changed, err
		}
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
	return p.verifyUnclassifiedRemnants(segment, infoChecked)
}

// trySkipSegment 判定白名单与放行字面量；命中时登记审计并回写原文。
func (p *segmentSafetyPass) trySkipSegment(segment *SafetySegment) (bool, error) {
	switch {
	case isWhitelistedSegment(p.snapshot, segment):
		if err := recordWhitelistAllowed(p.ctx, p.metadata, p.recorder, *segment); err != nil {
			return false, err
		}
	case allowlistSkipsWholeSegment(p.snapshot.settings.Allowlist, segment.Text):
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

// applyCredentialMatches 检测凭据：block 或不可变段拦截，mask 模式改写并登记审计。
// credentialSource 是检测时的原文；掩码会改写 segment.Text，命中偏移只对原文有效。
func (p *segmentSafetyPass) applyCredentialMatches(segment *SafetySegment) error {
	credentialSource := segment.Text
	credentialMatches := p.snapshot.credentialMatches(segment.Field, segment.Text)
	credentialMatches = filterAllowlistedCredentialMatches(credentialMatches, credentialSource, p.snapshot.settings.Allowlist)
	if len(credentialMatches) == 0 {
		return nil
	}

	mode := p.snapshot.settings.SensitiveData.Mode
	if mode == config.ContentSafetyModeBlock || mode == config.ContentSafetyModeMask && (!segment.Mutable || segment.Signed) {
		first := credentialMatches[0]
		return &ContentSafetyError{
			BlockType: sensitive.BlockTypeCredential,
			RuleName:  first.Rule,
			Snippet: safetyHitSnippet("block", *segment, credentialSource, safetyHit{
				rule:   first.Rule,
				start:  first.Start,
				end:    first.End,
				reveal: "[凭据已隐藏:" + first.Rule + "]",
			}),
		}
	}
	if mode == config.ContentSafetyModeMask {
		masked, maskErr := p.vault.Mask(segment.Text, credentialRedactionMatches(credentialMatches))
		if maskErr != nil {
			return maskErr
		}
		segment.Text = masked
		p.changed = true
	}
	return recordSafetyMatches(p.ctx, p.metadata, p.recorder, sensitive.BlockTypeCredential, mode, *segment, credentialSource, credentialHits(credentialMatches))
}

// applyInfoMatches 检测个人信息：在凭据掩码之后执行，命中偏移相对当前文本。
// 返回该片段是否属于参与个人信息检测的来源。
func (p *segmentSafetyPass) applyInfoMatches(segment *SafetySegment) (bool, error) {
	infoChecked := segment.Source == safetySourceUser || segment.Source == safetySourceSystem || segment.Source == safetySourceAssistant ||
		segment.Source == safetySourceToolResult || segment.Source == safetySourceToolArgument
	if !infoChecked {
		return false, nil
	}

	infoSource := segment.Text
	infoMatches := p.snapshot.infoMatches(segment.Field, segment.Text)
	infoMatches = filterAllowlistedInfoMatches(infoMatches, infoSource, p.snapshot.settings.Allowlist)
	if len(infoMatches) == 0 {
		return true, nil
	}

	mode := p.snapshot.settings.SensitiveData.Mode
	if mode == config.ContentSafetyModeBlock || mode == config.ContentSafetyModeMask && (!segment.Mutable || segment.Signed) {
		first := infoMatches[0]
		return true, &ContentSafetyError{
			BlockType: sensitive.BlockTypeSensitiveInfo,
			RuleName:  first.Rule,
			Snippet: safetyHitSnippet("block", *segment, infoSource, safetyHit{
				rule:   first.Rule,
				start:  first.Start,
				end:    first.End,
				reveal: first.Original,
			}),
		}
	}
	if mode == config.ContentSafetyModeMask {
		masked, maskErr := p.vault.Mask(segment.Text, infoRedactionMatches(infoMatches))
		if maskErr != nil {
			return true, maskErr
		}
		segment.Text = masked
		p.changed = true
	}
	return true, recordSafetyMatches(p.ctx, p.metadata, p.recorder, sensitive.BlockTypeSensitiveInfo, mode, *segment, infoSource, infoHits(infoMatches))
}

// applyCustomMatches 应用自定义规则（可逆脱敏，最低优先级）：仅 mask 模式参与，
// 且在凭据/个人信息之后执行——内置规则先占住各自区间，自定义规则只处理剩余
// 文本；且它是最后的掩码步骤，宽正则不会把已生成的占位符再包一层。
// 放行字面量过滤同样生效（命中原文与条目相等则丢弃）。
func (p *segmentSafetyPass) applyCustomMatches(segment *SafetySegment) error {
	if !reversibleRedactionEnabled(p.snapshot.settings) || p.snapshot.custom == nil || !p.snapshot.custom.Enabled() {
		return nil
	}
	customSource := segment.Text
	customMatches := p.snapshot.customMatches(segment.Text)
	customMatches = filterAllowlistedCustomMatches(customMatches, p.snapshot.settings.Allowlist)
	customMatches = sensitive.ResolveCustomOverlaps(customMatches)
	if len(customMatches) == 0 {
		return nil
	}
	if !segment.Mutable || segment.Signed {
		return &ContentSafetyError{BlockType: sensitive.BlockTypeCustomRule, RuleName: customMatches[0].Rule}
	}
	masked, maskErr := p.vault.Mask(segment.Text, customRedactionMatches(customMatches))
	if maskErr != nil {
		return maskErr
	}
	segment.Text = masked
	p.changed = true
	return recordSafetyMatches(p.ctx, p.metadata, p.recorder, sensitive.BlockTypeCustomRule,
		config.ContentSafetyModeMask, *segment, customSource, customHits(customMatches))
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
		matches = filterAllowlistedCredentialMatches(matches, segment.Text, p.snapshot.settings.Allowlist)
		if len(matches) > 0 {
			return fmt.Errorf("凭据脱敏后仍命中规则 %q", matches[0].Rule)
		}
	}
	if matches := p.snapshot.info.FindAll(segment.Text); len(matches) > 0 {
		matches = filterAllowlistedInfoMatches(matches, segment.Text, p.snapshot.settings.Allowlist)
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
	for index := range segments {
		segment := &segments[index]
		if p.skipped[index] || !redactionEnabled {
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
			return &ContentSafetyError{BlockType: sensitive.BlockTypeSensitiveInfo, RuleName: "known_sensitive_immutable"}
		}
		segment.Text = masked
		p.changed = true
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

func credentialRedactionMatches(matches []sensitive.CredentialMatch) []sensitive.RedactionMatch {
	result := make([]sensitive.RedactionMatch, 0, len(matches))
	for _, match := range matches {
		result = append(result, sensitive.RedactionMatch{
			Type: credentialPlaceholderType(match.Rule), Rule: match.Rule, Original: match.Original,
			Start: match.Start, End: match.End,
		})
	}
	return result
}

func infoRedactionMatches(matches []sensitive.InfoMatch) []sensitive.RedactionMatch {
	result := make([]sensitive.RedactionMatch, 0, len(matches))
	for _, match := range matches {
		kind := map[string]string{
			config.SensitiveInfoRulePhone: "PHONE", config.SensitiveInfoRuleIDCard: "ID_CARD",
			config.SensitiveInfoRuleEmail: "EMAIL", config.SensitiveInfoRuleIPAddress: "PRIVATE_IP",
			config.SensitiveInfoRuleBankCard: "BANK_CARD",
		}[match.Rule]
		result = append(result, sensitive.RedactionMatch{
			Type: kind, Rule: match.Rule, Original: match.Original, Start: match.Start, End: match.End,
		})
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

// credentialHits 把凭据命中转换为 safetyHit；reveal 只落规则名，明文不落库。
func credentialHits(matches []sensitive.CredentialMatch) []safetyHit {
	hits := make([]safetyHit, 0, len(matches))
	for _, match := range matches {
		hits = append(hits, safetyHit{
			rule:   match.Rule,
			start:  match.Start,
			end:    match.End,
			reveal: "[凭据已隐藏:" + match.Rule + "]",
		})
	}
	return hits
}

// infoHits 把敏感信息命中转换为 safetyHit；reveal 显示命中原文（管理员
// 已确认 PII 明文落库，用于拦截记录页审计定位）。
func infoHits(matches []sensitive.InfoMatch) []safetyHit {
	hits := make([]safetyHit, 0, len(matches))
	for _, match := range matches {
		hits = append(hits, safetyHit{
			rule:   match.Rule,
			start:  match.Start,
			end:    match.End,
			reveal: match.Original,
		})
	}
	return hits
}

// isWhitelistedSegment 判断片段是否命中白名单：仅 tool_result / tool_argument
// 来源、且携带的工具名出现在白名单 ToolNames 中时放行。白名单未启用或工具名
// 为空时一律不放行。
func isWhitelistedSegment(snapshot *contentSafetySnapshot, segment *SafetySegment) bool {
	if snapshot == nil || segment == nil {
		return false
	}
	whitelist := snapshot.settings.Whitelist
	if !whitelist.Enabled || len(whitelist.ToolNames) == 0 {
		return false
	}
	if segment.Source != safetySourceToolResult && segment.Source != safetySourceToolArgument {
		return false
	}
	toolName := strings.TrimSpace(segment.ToolName)
	if toolName == "" {
		return false
	}
	for _, allowed := range whitelist.ToolNames {
		if strings.TrimSpace(allowed) == toolName {
			return true
		}
	}
	return false
}
