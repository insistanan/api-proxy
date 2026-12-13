package sensitive

import (
	"sort"
	"sync/atomic"

	"insistanan/api-proxy/internal/infra/config"
)

// WordMatch 描述一次敏感词命中。Start 和 End 是原始 UTF-8 字符串的字节偏移，End 不包含在命中范围内。
type WordMatch struct {
	Word      string       `json:"word"`
	Canonical string       `json:"canonical"`
	Category  WordCategory `json:"category"`
	Start     int          `json:"start"`
	End       int          `json:"end"`
}

// WordFilter 保存不可变的已编译词库；Reload 成功后以原子方式替换当前快照。
type WordFilter struct {
	snapshot atomic.Pointer[compiledWordFilter]
}

type compiledWordFilter struct {
	enabled   bool
	automaton *acAutomaton
}

// NewWordFilter 根据设置编译敏感词过滤器。
func NewWordFilter(settings config.SensitiveWordConfig) (*WordFilter, error) {
	filter := &WordFilter{}
	if err := filter.Reload(settings); err != nil {
		return nil, err
	}
	return filter, nil
}

// Reload 先完整编译新词库，仅在编译成功后替换当前快照。
func (f *WordFilter) Reload(settings config.SensitiveWordConfig) error {
	patterns, err := compileWordPatterns(settings)
	if err != nil {
		return err
	}
	compiled := &compiledWordFilter{
		enabled:   settings.Enabled,
		automaton: buildACAutomaton(patterns),
	}
	f.snapshot.Store(compiled)
	return nil
}

// Enabled 返回当前快照的全局开关状态。
func (f *WordFilter) Enabled() bool {
	compiled := f.snapshot.Load()
	return compiled != nil && compiled.enabled
}

// FindFirst 返回扫描顺序中的第一个命中。
func (f *WordFilter) FindFirst(text string) (WordMatch, bool) {
	compiled := f.snapshot.Load()
	if compiled == nil || !compiled.enabled || compiled.automaton == nil {
		return WordMatch{}, false
	}
	var first WordMatch
	found := false
	compiled.automaton.scan(text, func(match WordMatch) bool {
		first = match
		found = true
		return false
	})
	return first, found
}

// FindAll 返回文本中的全部命中，包括重叠词条。
func (f *WordFilter) FindAll(text string) []WordMatch {
	compiled := f.snapshot.Load()
	if compiled == nil || !compiled.enabled || compiled.automaton == nil {
		return nil
	}
	matches := make([]WordMatch, 0)
	compiled.automaton.scan(text, func(match WordMatch) bool {
		matches = append(matches, match)
		return true
	})
	return matches
}

const acDenseThreshold = 16

type acAutomaton struct {
	nodes       []acNode
	dense       [][256]int32 // dense[0] 恒为根节点状态 0 的直接跳转表
	edgeBytes   []byte
	edgeTargets []int32
	outputs     []int32
	patterns    []compiledPattern
}

// acNode 使用无指针紧凑布局，减少 GC 扫描并消除每个节点的 map 哈希开销。
type acNode struct {
	failure   int32
	denseIdx  int32 // >= 0 表示通过 dense[denseIdx][b] 直接跳转；< 0 表示查 edgeBytes 切片
	edgeStart int32
	outStart  int32
	outLen    int32
	edgeLen   uint16
}

type acBuildEdge struct {
	b    byte
	next int32
}

type acBuildNode struct {
	edges   []acBuildEdge
	failure int32
	outputs []int32
}

func (n *acBuildNode) findEdge(b byte) (int32, bool) {
	for _, edge := range n.edges {
		if edge.b == b {
			return edge.next, true
		}
	}
	return 0, false
}

func buildACAutomaton(patterns []compiledPattern) *acAutomaton {
	buildNodes := make([]acBuildNode, 1, max(1, len(patterns)*4))
	copiedPatterns := append([]compiledPattern(nil), patterns...)

	for patternIndex, pattern := range copiedPatterns {
		state := int32(0)
		for i := 0; i < len(pattern.text); i++ {
			value := pattern.text[i]
			nextState, exists := buildNodes[state].findEdge(value)
			if !exists {
				nextState = int32(len(buildNodes))
				buildNodes[state].edges = append(buildNodes[state].edges, acBuildEdge{b: value, next: nextState})
				buildNodes = append(buildNodes, acBuildNode{})
			}
			state = nextState
		}
		buildNodes[state].outputs = append(buildNodes[state].outputs, int32(patternIndex))
	}

	// 按字节排序边表，保证 BFS 与二分查找稳定有序。
	for i := range buildNodes {
		edges := buildNodes[i].edges
		if len(edges) > 1 {
			sort.Slice(edges, func(a, b int) bool { return edges[a].b < edges[b].b })
		}
	}

	queue := make([]int32, 0, len(buildNodes))
	for _, edge := range buildNodes[0].edges {
		queue = append(queue, edge.next)
	}
	for head := 0; head < len(queue); head++ {
		state := queue[head]
		for _, edge := range buildNodes[state].edges {
			value, nextState := edge.b, edge.next
			queue = append(queue, nextState)
			failure := buildNodes[state].failure
			for failure != 0 {
				if _, exists := buildNodes[failure].findEdge(value); exists {
					break
				}
				failure = buildNodes[failure].failure
			}
			if candidate, exists := buildNodes[failure].findEdge(value); exists && candidate != nextState {
				buildNodes[nextState].failure = candidate
			}
			failureOutputs := buildNodes[buildNodes[nextState].failure].outputs
			if len(failureOutputs) > 0 {
				buildNodes[nextState].outputs = append(buildNodes[nextState].outputs, failureOutputs...)
			}
		}
	}

	totalSparseEdges := 0
	totalOutputs := 0
	denseCount := 1 // 根节点始终使用 dense[0]
	for i := range buildNodes {
		totalOutputs += len(buildNodes[i].outputs)
		if i == 0 {
			continue
		}
		if len(buildNodes[i].edges) >= acDenseThreshold {
			denseCount++
		} else {
			totalSparseEdges += len(buildNodes[i].edges)
		}
	}

	automaton := &acAutomaton{
		nodes:       make([]acNode, len(buildNodes)),
		dense:       make([][256]int32, denseCount),
		edgeBytes:   make([]byte, 0, totalSparseEdges),
		edgeTargets: make([]int32, 0, totalSparseEdges),
		outputs:     make([]int32, 0, totalOutputs),
		patterns:    copiedPatterns,
	}

	nextDense := int32(1)
	for i := range buildNodes {
		src := &buildNodes[i]
		dst := &automaton.nodes[i]
		dst.failure = src.failure
		dst.denseIdx = -1
		if len(src.outputs) > 0 {
			dst.outStart = int32(len(automaton.outputs))
			dst.outLen = int32(len(src.outputs))
			automaton.outputs = append(automaton.outputs, src.outputs...)
		}
		if i == 0 {
			dst.denseIdx = 0
			for _, edge := range src.edges {
				automaton.dense[0][edge.b] = edge.next
			}
		} else if len(src.edges) >= acDenseThreshold {
			dst.denseIdx = nextDense
			for _, edge := range src.edges {
				automaton.dense[nextDense][edge.b] = edge.next
			}
			nextDense++
		} else if len(src.edges) > 0 {
			dst.edgeStart = int32(len(automaton.edgeBytes))
			dst.edgeLen = uint16(len(src.edges))
			for _, edge := range src.edges {
				automaton.edgeBytes = append(automaton.edgeBytes, edge.b)
				automaton.edgeTargets = append(automaton.edgeTargets, edge.next)
			}
		}
	}
	return automaton
}

func (a *acAutomaton) transition(state int32, value byte) (int32, bool) {
	node := &a.nodes[state]
	if node.denseIdx >= 0 {
		next := a.dense[node.denseIdx][value]
		return next, next > 0
	}
	start := int(node.edgeStart)
	n := int(node.edgeLen)
	if n == 0 {
		return 0, false
	}
	end := start + n
	if n <= 8 {
		for i := start; i < end; i++ {
			if a.edgeBytes[i] == value {
				return a.edgeTargets[i], true
			}
		}
		return 0, false
	}
	lo, hi := start, end
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if a.edgeBytes[mid] < value {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < end && a.edgeBytes[lo] == value {
		return a.edgeTargets[lo], true
	}
	return 0, false
}

func (a *acAutomaton) scan(text string, yield func(WordMatch) bool) {
	if len(a.patterns) == 0 || len(a.dense) == 0 {
		return
	}
	root := &a.dense[0]
	state := int32(0)
	for index := 0; index < len(text); index++ {
		value := text[index]
		if state == 0 {
			state = root[value]
			if state == 0 {
				continue
			}
		} else {
			for {
				if next, exists := a.transition(state, value); exists {
					state = next
					break
				}
				state = a.nodes[state].failure
				if state == 0 {
					state = root[value]
					break
				}
			}
		}

		node := &a.nodes[state]
		if node.outLen == 0 {
			continue
		}
		outs := a.outputs[node.outStart : node.outStart+node.outLen]
		end := index + 1
		for _, patternIndex := range outs {
			pattern := a.patterns[patternIndex]
			if !yield(WordMatch{
				Word:      pattern.text,
				Canonical: pattern.canonical,
				Category:  pattern.category,
				Start:     end - len(pattern.text),
				End:       end,
			}) {
				return
			}
		}
	}
}
