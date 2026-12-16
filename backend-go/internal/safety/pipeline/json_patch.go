package pipeline

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

// 本文件借鉴 magpie/internal/redact/json.go 的零破坏字节级 JSON 扫描思想：
// 当脱敏仅改写少量可读字符串字段时，直接按路径定位原始 JSON 中的目标字符串
// 字面量区间并原地拼接替换，保持其余历史字节、对象键序与格式逐字节不变，
// 避免全量 Marshal 破坏上游 Prompt Cache。遇到嵌套 JSON 字符串或复杂键名时
// 返回 ok=false，由调用方无缝回退到全量序列化。

type jsonStringEdit struct {
	path     string
	oldValue string
	newValue string
}

type jsonPathSegment struct {
	isIndex bool
	key     string
	index   int
}

type jsonPatchRange struct {
	start    int
	end      int
	newValue string
}

type jsonPathTrie struct {
	children map[string]*jsonPathTrie
	indices  map[int]*jsonPathTrie
	editIdx  int // >=0 表示命中 edits[editIdx]
}

func newJSONPathTrie() *jsonPathTrie {
	return &jsonPathTrie{editIdx: -1}
}

func patchChangedSegments(raw []byte, segments []SafetySegment) ([]byte, bool) {
	edits := make([]jsonStringEdit, 0, 4)
	for i := range segments {
		seg := &segments[i]
		if !seg.Changed {
			continue
		}
		if !seg.Mutable || seg.Signed || seg.NonPatchable {
			return nil, false
		}
		edits = append(edits, jsonStringEdit{path: seg.Path, oldValue: seg.Original, newValue: seg.Text})
	}
	if len(edits) == 0 {
		return nil, false
	}
	return patchJSONStringEdits(raw, edits)
}

func patchJSONStringEdits(raw []byte, edits []jsonStringEdit) ([]byte, bool) {
	if len(edits) == 0 {
		return raw, true
	}
	root := newJSONPathTrie()
	for i, edit := range edits {
		segs, ok := parseJSONPatchPath(edit.path)
		if !ok || len(segs) == 0 {
			return nil, false
		}
		node := root
		for _, seg := range segs {
			if seg.isIndex {
				if node.indices == nil {
					node.indices = make(map[int]*jsonPathTrie)
				}
				next := node.indices[seg.index]
				if next == nil {
					next = newJSONPathTrie()
					node.indices[seg.index] = next
				}
				node = next
			} else {
				if node.children == nil {
					node.children = make(map[string]*jsonPathTrie)
				}
				next := node.children[seg.key]
				if next == nil {
					next = newJSONPathTrie()
					node.children[seg.key] = next
				}
				node = next
			}
		}
		if node.editIdx >= 0 {
			return nil, false
		}
		node.editIdx = i
	}

	scanner := jsonPatchScanner{
		raw:    raw,
		edits:  edits,
		found:  make([]jsonPatchRange, len(edits)),
		counts: make([]int, len(edits)),
	}
	if !scanner.walkValue(root) {
		return nil, false
	}
	scanner.skipWS()
	if scanner.pos != len(scanner.raw) {
		return nil, false
	}
	for _, count := range scanner.counts {
		if count != 1 {
			return nil, false
		}
	}
	return applyJSONPatchRanges(raw, scanner.found)
}

func parseJSONPatchPath(path string) ([]jsonPathSegment, bool) {
	if path == "" {
		return nil, false
	}
	var segs []jsonPathSegment
	i := 0
	for i < len(path) {
		switch path[i] {
		case '.':
			i++
			if i >= len(path) || path[i] == '.' || path[i] == '[' {
				return nil, false
			}
		case '[':
			end := strings.IndexByte(path[i+1:], ']')
			if end <= 0 {
				return nil, false
			}
			idx, err := strconv.Atoi(path[i+1 : i+1+end])
			if err != nil || idx < 0 {
				return nil, false
			}
			segs = append(segs, jsonPathSegment{isIndex: true, index: idx})
			i += end + 2
		default:
			start := i
			for i < len(path) && path[i] != '.' && path[i] != '[' && path[i] != ']' {
				i++
			}
			if i == start || (i < len(path) && path[i] == ']') {
				return nil, false
			}
			segs = append(segs, jsonPathSegment{key: path[start:i]})
		}
	}
	return segs, true
}

func applyJSONPatchRanges(raw []byte, ranges []jsonPatchRange) ([]byte, bool) {
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })
	for i := 1; i < len(ranges); i++ {
		if ranges[i].start < ranges[i-1].end {
			return nil, false
		}
	}
	var out bytes.Buffer
	out.Grow(len(raw) + len(ranges)*32)
	last := 0
	for _, item := range ranges {
		encoded, err := codec.MarshalJSONNoEscape(item.newValue)
		if err != nil {
			return nil, false
		}
		out.Write(raw[last:item.start])
		out.Write(encoded)
		last = item.end
	}
	out.Write(raw[last:])
	return out.Bytes(), true
}

type jsonPatchScanner struct {
	raw    []byte
	pos    int
	edits  []jsonStringEdit
	found  []jsonPatchRange
	counts []int
}

func (s *jsonPatchScanner) skipWS() {
	for s.pos < len(s.raw) {
		switch s.raw[s.pos] {
		case ' ', '\t', '\r', '\n':
			s.pos++
		default:
			return
		}
	}
}

func (s *jsonPatchScanner) walkValue(node *jsonPathTrie) bool {
	s.skipWS()
	if s.pos >= len(s.raw) {
		return false
	}
	if node == nil {
		return s.skipValue()
	}
	if node.editIdx >= 0 {
		if len(node.children) > 0 || len(node.indices) > 0 {
			return false
		}
		start := s.pos
		if !s.skipString() {
			return false
		}
		idx := node.editIdx
		actual, ok := decodeJSONString(s.raw[start:s.pos])
		if !ok || actual != s.edits[idx].oldValue {
			return false
		}
		s.counts[idx]++
		if s.counts[idx] > 1 {
			return false
		}
		s.found[idx] = jsonPatchRange{start: start, end: s.pos, newValue: s.edits[idx].newValue}
		return true
	}
	switch s.raw[s.pos] {
	case '{':
		return s.walkObject(node)
	case '[':
		return s.walkArray(node)
	default:
		return s.skipValue()
	}
}

func (s *jsonPatchScanner) walkObject(node *jsonPathTrie) bool {
	s.pos++ // '{'
	s.skipWS()
	if s.pos < len(s.raw) && s.raw[s.pos] == '}' {
		s.pos++
		return true
	}
	for {
		s.skipWS()
		keyStart := s.pos
		if !s.skipString() {
			return false
		}
		keyRaw := s.raw[keyStart:s.pos]
		key, ok := decodeJSONString(keyRaw)
		if !ok {
			return false
		}
		s.skipWS()
		if s.pos >= len(s.raw) || s.raw[s.pos] != ':' {
			return false
		}
		s.pos++
		var child *jsonPathTrie
		if node != nil && node.children != nil {
			child = node.children[key]
		}
		if !s.walkValue(child) {
			return false
		}
		s.skipWS()
		if s.pos >= len(s.raw) {
			return false
		}
		if s.raw[s.pos] == ',' {
			s.pos++
			continue
		}
		if s.raw[s.pos] == '}' {
			s.pos++
			return true
		}
		return false
	}
}

func (s *jsonPatchScanner) walkArray(node *jsonPathTrie) bool {
	s.pos++ // '['
	s.skipWS()
	if s.pos < len(s.raw) && s.raw[s.pos] == ']' {
		s.pos++
		return true
	}
	for index := 0; ; index++ {
		var child *jsonPathTrie
		if node != nil && node.indices != nil {
			child = node.indices[index]
		}
		if !s.walkValue(child) {
			return false
		}
		s.skipWS()
		if s.pos >= len(s.raw) {
			return false
		}
		if s.raw[s.pos] == ',' {
			s.pos++
			continue
		}
		if s.raw[s.pos] == ']' {
			s.pos++
			return true
		}
		return false
	}
}

func (s *jsonPatchScanner) skipValue() bool {
	s.skipWS()
	if s.pos >= len(s.raw) {
		return false
	}
	switch s.raw[s.pos] {
	case '"':
		return s.skipString()
	case '{':
		return s.skipContainer('{', '}')
	case '[':
		return s.skipContainer('[', ']')
	case 't':
		return s.skipLiteral("true")
	case 'f':
		return s.skipLiteral("false")
	case 'n':
		return s.skipLiteral("null")
	default:
		return s.skipNumber()
	}
}

func (s *jsonPatchScanner) skipContainer(openByte, closeByte byte) bool {
	s.pos++
	depth := 1
	for s.pos < len(s.raw) && depth > 0 {
		switch s.raw[s.pos] {
		case '"':
			if !s.skipString() {
				return false
			}
		case openByte:
			depth++
			s.pos++
		case closeByte:
			depth--
			s.pos++
		default:
			s.pos++
		}
	}
	return depth == 0
}

func (s *jsonPatchScanner) skipString() bool {
	if s.pos >= len(s.raw) || s.raw[s.pos] != '"' {
		return false
	}
	s.pos++
	for s.pos < len(s.raw) {
		c := s.raw[s.pos]
		if c == '"' {
			s.pos++
			return true
		}
		if c == '\\' {
			s.pos += 2
			continue
		}
		s.pos++
	}
	return false
}

func (s *jsonPatchScanner) skipLiteral(lit string) bool {
	if s.pos+len(lit) > len(s.raw) || string(s.raw[s.pos:s.pos+len(lit)]) != lit {
		return false
	}
	s.pos += len(lit)
	return true
}

func (s *jsonPatchScanner) skipNumber() bool {
	start := s.pos
	for s.pos < len(s.raw) {
		switch s.raw[s.pos] {
		case ' ', '\t', '\r', '\n', ',', '}', ']':
			return s.pos > start
		default:
			s.pos++
		}
	}
	return s.pos > start
}

func decodeJSONString(raw []byte) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return "", false
	}
	inner := raw[1 : len(raw)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return string(inner), true
	}
	var out string
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", false
	}
	return out, true
}
