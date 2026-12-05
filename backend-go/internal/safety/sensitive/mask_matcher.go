package sensitive

import (
	"fmt"
	"strings"
)

// embeddedOriginalBlockMinBytes 是已知原值嵌入更长标识符时阻断的最小字节数。
// 更短的原值（如 abc12345）与文件名、变量名碰巧重合的概率高，跳过不替换；
// 足够长的原值几乎不可能偶然重合，嵌入即视为真实泄露，必须阻断。
const embeddedOriginalBlockMinBytes = 16

// maskMatcher 按最长优先替换已登记原值，并要求原值两端落在标识符边界上。
// 原值首尾若本身是标点，则该侧不要求边界。
type maskMatcher struct {
	first [256]bool
	nodes []maskNode
}

type maskNode struct {
	next        map[byte]int32
	placeholder string
	terminal    bool
}

type maskCandidate struct {
	end  int
	node int32
}

func newMaskMatcher(byOriginal map[string]string) *maskMatcher {
	matcher := &maskMatcher{nodes: []maskNode{{next: make(map[byte]int32)}}}
	for original, placeholder := range byOriginal {
		if original == "" {
			continue
		}
		matcher.first[original[0]] = true
		node := int32(0)
		for index := 0; index < len(original); index++ {
			value := original[index]
			child, exists := matcher.nodes[node].next[value]
			if !exists {
				child = int32(len(matcher.nodes))
				matcher.nodes[node].next[value] = child
				matcher.nodes = append(matcher.nodes, maskNode{next: make(map[byte]int32)})
			}
			node = child
		}
		matcher.nodes[node].terminal = true
		matcher.nodes[node].placeholder = placeholder
	}
	return matcher
}

// replace 返回替换后的文本。长原值嵌入更长标识符时返回错误，此时文本不可用。
func (m *maskMatcher) replace(text string) (string, error) {
	var out strings.Builder
	last := 0
	for index := 0; index < len(text); {
		if !m.first[text[index]] {
			index++
			continue
		}
		end, placeholder, err := m.matchAt(text, index)
		if err != nil {
			return text, err
		}
		if end < 0 {
			index++
			continue
		}
		out.WriteString(text[last:index])
		out.WriteString(placeholder)
		index, last = end, end
	}
	if last == 0 {
		return text, nil
	}
	out.WriteString(text[last:])
	return out.String(), nil
}

func (m *maskMatcher) matchAt(text string, start int) (int, string, error) {
	var buffer [8]maskCandidate
	candidates := buffer[:0]
	node := int32(0)
	for index := start; index < len(text); index++ {
		child, exists := m.nodes[node].next[text[index]]
		if !exists {
			break
		}
		node = child
		if m.nodes[node].terminal {
			candidates = append(candidates, maskCandidate{end: index + 1, node: node})
		}
	}
	for index := len(candidates) - 1; index >= 0; index-- {
		candidate := candidates[index]
		if embeddedInIdentifier(text, start, candidate.end) {
			if candidate.end-start >= embeddedOriginalBlockMinBytes {
				return -1, "", fmt.Errorf("已识别的敏感原值 %s 嵌入在更长的标识符中，无法安全脱敏", m.nodes[candidate.node].placeholder)
			}
			continue
		}
		return candidate.end, m.nodes[candidate.node].placeholder, nil
	}
	return -1, "", nil
}

func embeddedInIdentifier(text string, start, end int) bool {
	if isPlaceholderIdentifierByte(text[start]) && start > 0 && isPlaceholderIdentifierByte(text[start-1]) {
		return true
	}
	return isPlaceholderIdentifierByte(text[end-1]) && end < len(text) && isPlaceholderIdentifierByte(text[end])
}
