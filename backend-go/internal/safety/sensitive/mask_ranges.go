package sensitive

import (
	"fmt"
	"sort"
	"strings"
)

func sortedRedactionMatches(matches []RedactionMatch) []RedactionMatch {
	matches = append([]RedactionMatch(nil), matches...)
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].Start != matches[j].Start {
			return matches[i].Start < matches[j].Start
		}
		return matches[i].End > matches[j].End
	})
	return matches
}

// MaskOverlapping 保留每个检测原值的映射，再合并重叠或相接区间。
// 所有检测器必须使用同一份原文，不能传入已被其他检测器替换后的偏移。
func (v *Vault) MaskOverlapping(text string, matches []RedactionMatch) (string, error) {
	if len(matches) == 0 {
		if v == nil {
			return "", fmt.Errorf("敏感信息映射仓未初始化")
		}
		return text, v.ValidateRequestPlaceholders(text)
	}
	var batch MaskBatch
	if err := batch.Add(v, text, matches); err != nil {
		return "", err
	}
	if err := v.prepareMappings(batch.matches, text); err != nil {
		return "", err
	}
	return v.maskSorted(text, batch.resolved)
}

// MaskBatch 收集请求中已经过区间校验的原值和合并值。只在本轮请求内使用。
type MaskBatch struct {
	matches  []RedactionMatch
	resolved []RedactionMatch
}

// Add 在登记前校验原有占位符，不能用本批新建映射为输入授权。
func (b *MaskBatch) Add(v *Vault, text string, matches []RedactionMatch) error {
	if v == nil {
		return fmt.Errorf("敏感信息映射仓未初始化")
	}
	if err := v.ValidateRequestPlaceholders(text); err != nil {
		return err
	}
	matches = sortedRedactionMatches(matches)
	var protected [][]int
	if strings.Contains(text, "MASKED_") {
		protected = reservedPlaceholderPattern.FindAllStringIndex(text, -1)
	}
	protectedIndex := 0
	for _, match := range matches {
		if err := v.ctx.Err(); err != nil {
			return err
		}
		if match.Start < 0 || match.End > len(text) || match.Start >= match.End || text[match.Start:match.End] != match.Original {
			return fmt.Errorf("敏感信息规则 %q 返回了无效区间或不一致的原文", match.Rule)
		}
		for protectedIndex < len(protected) && protected[protectedIndex][1] <= match.Start {
			protectedIndex++
		}
		if protectedIndex < len(protected) && protected[protectedIndex][0] < match.End {
			return fmt.Errorf("敏感信息规则 %q 的命中覆盖了已有占位符，无法安全建立映射", match.Rule)
		}
	}
	resolved := make([]RedactionMatch, 0, len(matches))
	for _, match := range matches {
		if err := v.ctx.Err(); err != nil {
			return err
		}
		last := len(resolved) - 1
		if last >= 0 && match.End <= resolved[last].End {
			continue
		}
		if last >= 0 && match.Start <= resolved[last].End {
			// 左边界已经扩过，只找新增尾部的右边界，避免连续短命中反复扫描整段标识符。
			end := match.End
			if embeddedInIdentifier(text, match.Start, match.End) {
				for end < len(text) && isPlaceholderIdentifierByte(text[end]) {
					end++
				}
			}
			resolved[last].End = end
			continue
		}
		if embeddedInIdentifier(text, match.Start, match.End) {
			match.Start, match.End = identifierMaskBounds(text, match.Start, match.End)
		}
		// 扩大的左边界可能刚好触及前一命中的右边界。
		if last >= 0 && match.Start <= resolved[last].End {
			resolved[last].End = max(resolved[last].End, match.End)
			continue
		}
		resolved = append(resolved, match)
	}
	for index := range resolved {
		match := &resolved[index]
		match.Original = text[match.Start:match.End]
	}
	if err := v.ctx.Err(); err != nil {
		return err
	}
	if err := v.Err(); err != nil {
		return err
	}
	b.matches = append(b.matches, matches...)
	b.matches = append(b.matches, resolved...)
	b.resolved = resolved
	return nil
}

// Prepare 仅用于已通过 ReserveText / ReserveBytes 登记全部原文的请求。
// MaskKnown 随后使用整批映射统一生成最终文本。
func (b *MaskBatch) Prepare(v *Vault) error {
	if len(b.matches) == 0 {
		return nil
	}
	return v.prepareMappings(b.matches, "")
}
