package sensitive

import (
	"fmt"
	"sort"
	"strings"
)

// embeddedOriginalMinBytes 是已知原值嵌入更长标识符时扩大脱敏范围的最小字节数。
// 更短的原值（如 abc12345）与文件名、变量名碰巧重合的概率高，仍跳过不替换。
const embeddedOriginalMinBytes = 16

// embeddedOriginalError 将需要扩大范围的匹配交给 Vault 登记完整标识符映射。
// 普通匹配继续复用只读匹配器，不为每次扫描收集区间。
type embeddedOriginalError struct {
	end         int
	placeholder string
}

func (e *embeddedOriginalError) Error() string {
	return fmt.Sprintf("已识别的敏感原值 %s 嵌入在更长的标识符中，需要扩大脱敏范围", e.placeholder)
}

// maskMatcher 按最长优先替换已登记原值，并要求原值两端落在标识符边界上。
// 原值首尾若本身是标点，则该侧不要求边界。
// 使用扁平数组紧凑 Trie + 根节点直接索引表 + 4-gram Bloom 位图预筛（复用
// magpie 已知值扫描思想），对绝大多数无命中字节单条位运算直接跳过。
type maskMatcher struct {
	root        [256]int32 // 0 表示该首字节无登记原值，>0 直接指向深度 1 节点
	nodes       []maskNode
	edgeBytes   []byte
	edgeTargets []int32
	minLen      int
	hasShort    bool
	bloom       [1 << 11]uint64 // 131,072 bits (16 KiB) 4-gram 预筛位图
}

const maskBloomMinBytes = 4

func maskFourGram(s string, i int) uint32 {
	g := uint32(s[i]) | uint32(s[i+1])<<8 | uint32(s[i+2])<<16 | uint32(s[i+3])<<24
	return (g * 2654435761) >> 15
}

func (m *maskMatcher) mayMatchAt(text string, index int) bool {
	if m.hasShort {
		return true
	}
	if index+maskBloomMinBytes > len(text) {
		return false
	}
	g := maskFourGram(text, index)
	return m.bloom[g>>6]&(1<<(g&63)) != 0
}

type maskNode struct {
	placeholder string
	edgeStart   int32
	edgeLen     uint16
	terminal    bool
}

type maskBuildEdge struct {
	b    byte
	next int32
}

type maskBuildNode struct {
	edges       []maskBuildEdge
	placeholder string
	terminal    bool
}

type maskCandidate struct {
	end  int
	node int32
}

func newMaskMatcher(byOriginal map[string]string) *maskMatcher {
	buildNodes := make([]maskBuildNode, 1, max(1, len(byOriginal)*8))
	minLen := 0
	hasShort := false
	var bloom [1 << 11]uint64
	for original, placeholder := range byOriginal {
		if original == "" {
			continue
		}
		if minLen == 0 || len(original) < minLen {
			minLen = len(original)
		}
		if len(original) < maskBloomMinBytes {
			hasShort = true
		} else {
			g := maskFourGram(original, 0)
			bloom[g>>6] |= 1 << (g & 63)
		}
		node := int32(0)
		for index := 0; index < len(original); index++ {
			value := original[index]
			child := int32(0)
			for _, edge := range buildNodes[node].edges {
				if edge.b == value {
					child = edge.next
					break
				}
			}
			if child == 0 {
				child = int32(len(buildNodes))
				buildNodes[node].edges = append(buildNodes[node].edges, maskBuildEdge{b: value, next: child})
				buildNodes = append(buildNodes, maskBuildNode{})
			}
			node = child
		}
		buildNodes[node].terminal = true
		buildNodes[node].placeholder = placeholder
	}

	totalEdges := 0
	for i := 1; i < len(buildNodes); i++ {
		edges := buildNodes[i].edges
		if len(edges) > 1 {
			sort.Slice(edges, func(a, b int) bool { return edges[a].b < edges[b].b })
		}
		totalEdges += len(edges)
	}

	matcher := &maskMatcher{
		nodes:       make([]maskNode, len(buildNodes)),
		edgeBytes:   make([]byte, 0, totalEdges),
		edgeTargets: make([]int32, 0, totalEdges),
		minLen:      minLen,
		hasShort:    hasShort,
		bloom:       bloom,
	}
	for _, edge := range buildNodes[0].edges {
		matcher.root[edge.b] = edge.next
	}
	for i := 1; i < len(buildNodes); i++ {
		src := &buildNodes[i]
		dst := &matcher.nodes[i]
		dst.placeholder = src.placeholder
		dst.terminal = src.terminal
		if len(src.edges) > 0 {
			dst.edgeStart = int32(len(matcher.edgeBytes))
			dst.edgeLen = uint16(len(src.edges))
			for _, edge := range src.edges {
				matcher.edgeBytes = append(matcher.edgeBytes, edge.b)
				matcher.edgeTargets = append(matcher.edgeTargets, edge.next)
			}
		}
	}
	return matcher
}

// replace 返回替换后的文本。长原值嵌入更长标识符时交给调用方扩大脱敏范围。
func (m *maskMatcher) replace(text string) (string, error) {
	if m.minLen == 0 || len(text) < m.minLen {
		return text, nil
	}
	var out strings.Builder
	last := 0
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
		end, placeholder, err := m.matchAt(text, index, firstNode)
		if err != nil {
			return text, err
		}
		if end < 0 {
			index++
			continue
		}
		// 另一个原值可能起于当前命中内部并延伸到外部，交由区间合并保护完整并集。
		overlapLimit := min(end, limit)
		for next := index + 1; next < overlapLimit; next++ {
			if !m.mayMatchAt(text, next) {
				continue
			}
			nextNode := m.root[text[next]]
			if nextNode == 0 {
				continue
			}
			overlapEnd, _, overlapErr := m.matchAt(text, next, nextNode)
			if overlapErr != nil && overlapErr.end > end {
				return text, overlapErr
			}
			if overlapEnd > end {
				return text, &embeddedOriginalError{end: overlapEnd, placeholder: placeholder}
			}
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

func (m *maskMatcher) lookupEdge(node *maskNode, b byte) int32 {
	start := int(node.edgeStart)
	n := int(node.edgeLen)
	end := start + n
	if n <= 8 {
		for i := start; i < end; i++ {
			if m.edgeBytes[i] == b {
				return m.edgeTargets[i]
			}
		}
		return 0
	}
	lo, hi := start, end
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if m.edgeBytes[mid] < b {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < end && m.edgeBytes[lo] == b {
		return m.edgeTargets[lo]
	}
	return 0
}

func (m *maskMatcher) matchAt(text string, start int, firstNode int32) (int, string, *embeddedOriginalError) {
	var buffer [8]maskCandidate
	candidates := buffer[:0]
	node := firstNode
	if m.nodes[node].terminal {
		candidates = append(candidates, maskCandidate{end: start + 1, node: node})
	}
	for index := start + 1; index < len(text); index++ {
		n := &m.nodes[node]
		if n.edgeLen == 0 {
			break
		}
		b := text[index]
		var child int32
		if n.edgeLen == 1 {
			if m.edgeBytes[n.edgeStart] != b {
				break
			}
			child = m.edgeTargets[n.edgeStart]
		} else {
			child = m.lookupEdge(n, b)
			if child == 0 {
				break
			}
		}
		node = child
		if m.nodes[node].terminal {
			candidates = append(candidates, maskCandidate{end: index + 1, node: node})
		}
	}
	for index := len(candidates) - 1; index >= 0; index-- {
		candidate := candidates[index]
		if embeddedInIdentifier(text, start, candidate.end) {
			if candidate.end-start >= embeddedOriginalMinBytes {
				return -1, "", &embeddedOriginalError{end: candidate.end, placeholder: m.nodes[candidate.node].placeholder}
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
