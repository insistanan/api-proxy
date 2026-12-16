package sensitive

import "strings"

// maskKnownIdentifiers 为包含长敏感原值的完整标识符建立映射，避免子串替换
// 产生粘连占位符。只有普通扫描发现嵌入命中时，才收集、合并区间并写入映射。
func (v *Vault) maskKnownIdentifiers(matcher *maskMatcher, text string) (string, error) {
	var matches []RedactionMatch
	last := 0
	if strings.Contains(text, "MASKED_") {
		// 扩大范围不能把已有的粘连或未授权占位符藏进新映射。
		if err := v.ValidateRequestPlaceholders(text); err != nil {
			return "", err
		}
		for _, span := range reservedPlaceholderPattern.FindAllStringIndex(text, -1) {
			matches = matcher.appendIdentifierMatches(text[last:span[0]], last, matches)
			last = span[1]
		}
	}
	matches = matcher.appendIdentifierMatches(text[last:], last, matches)
	for index := range matches {
		match := &matches[index]
		match.Original = text[match.Start:match.End]
	}
	return v.Mask(text, matches)
}

func (m *maskMatcher) appendIdentifierMatches(text string, offset int, matches []RedactionMatch) []RedactionMatch {
	if m.minLen == 0 || len(text) < m.minLen {
		return matches
	}
	limit := len(text) - m.minLen + 1
	for index := 0; index < limit; {
		if !m.mayMatchAt(text, index) {
			index++
			continue
		}
		firstNode := m.root[text[index]]
		if firstNode == 0 {
			index++
			continue
		}
		end, _, err := m.matchAt(text, index, firstNode)
		if err != nil {
			end = err.end
		}
		if end < 0 {
			index++
			continue
		}
		if len(matches) > 0 && index+offset < matches[len(matches)-1].End {
			previous := &matches[len(matches)-1]
			if end+offset > previous.End {
				stop := end
				for stop < len(text) && isPlaceholderIdentifierByte(text[stop]) {
					stop++
				}
				previous.End = stop + offset
			}
			// 已覆盖的标识符不重复寻找边界，避免重复原值使扫描退化为平方复杂度。
			index++
			continue
		}
		start, stop := identifierMaskBounds(text, index, end)
		start, stop = start+offset, stop+offset
		if len(matches) > 0 && start <= matches[len(matches)-1].End {
			previous := &matches[len(matches)-1]
			previous.Start = min(previous.Start, start)
			previous.End = max(previous.End, stop)
		} else {
			matches = append(matches, RedactionMatch{Type: "SENSITIVE", Rule: "known_sensitive_identifier", Start: start, End: stop})
		}
		// 命中内部也可能起始另一个原值，其末尾可能超出当前保护范围。
		index++
	}
	return matches
}

func identifierMaskBounds(text string, start, end int) (int, int) {
	for start > 0 && isPlaceholderIdentifierByte(text[start-1]) {
		start--
	}
	for end < len(text) && isPlaceholderIdentifierByte(text[end]) {
		end++
	}
	return start, end
}
