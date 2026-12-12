package sensitive

import "strings"

// 本文件的 gate 都是"必要条件预筛"：返回 false 时对应规则必然无命中，返回 true
// 只表示需要继续跑正则。判定一律按规则正则的字面结构推导，不凭经验放宽或收紧。
//
// Go 的 (?i) 会把 'ſ'(U+017F) 折叠为 s、'K'(U+212A) 折叠为 k，按 ASCII 推导的
// 必要条件对含这两个字符的文本不再成立，此时统一放行（API 密钥规则）或回退到
// 旧的宽松 gate（赋值型规则），保证 gate 不改变任何检测结果。

type byteClass [256]bool

func newByteClass(chars string, ranges ...[2]byte) *byteClass {
	var class byteClass
	for index := 0; index < len(chars); index++ {
		class[chars[index]] = true
	}
	for _, span := range ranges {
		for value := int(span[0]); value <= int(span[1]); value++ {
			class[value] = true
		}
	}
	return &class
}

// notByteClass 返回除 excluded 之外所有字节的集合，对应正则的 [^...]。
func notByteClass(excluded string) *byteClass {
	var class byteClass
	for value := range class {
		class[value] = true
	}
	for index := 0; index < len(excluded); index++ {
		class[excluded[index]] = false
	}
	return &class
}

var (
	alnumRanges = [][2]byte{{'a', 'z'}, {'A', 'Z'}, {'0', '9'}}

	alnumClass   = newByteClass("", alnumRanges...)        // [A-Za-z0-9]
	keyClass     = newByteClass("_-", alnumRanges...)      // [A-Za-z0-9_-]
	patClass     = newByteClass("_", alnumRanges...)       // [A-Za-z0-9_]
	bearerClass  = newByteClass("._~+/=-", alnumRanges...) // [A-Za-z0-9._~+/=-]
	valueClass   = newByteClass("+/=_-", alnumRanges...)   // [A-Za-z0-9+/=_-]
	assignName   = newByteClass("_.-", alnumRanges...)     // [A-Za-z0-9_.-]
	uriUserClass = notByteClass("/:@ \t\n\f\r")            // [^/\s:@]
	uriPassClass = notByteClass("@/ \t\n\f\r")             // [^@\s/]
)

func lowerASCII(value byte) byte {
	if value >= 'A' && value <= 'Z' {
		return value + 32
	}
	return value
}

// isRE2Space 与 RE2 的 \s 一致：[\t\n\f\r ]。
func isRE2Space(value byte) bool {
	return value == ' ' || value == '\t' || value == '\n' || value == '\f' || value == '\r'
}

// matchFold 判断 text[at:] 是否以 ASCII 小写词 lower 开头（大小写无关）。
func matchFold(text string, at int, lower string) bool {
	if at+len(lower) > len(text) {
		return false
	}
	for index := 0; index < len(lower); index++ {
		if lowerASCII(text[at+index]) != lower[index] {
			return false
		}
	}
	return true
}

// hasRun 判断 text[from:] 是否至少有 need 个连续属于 class 的字节。
func hasRun(text string, from, need int, class *byteClass) bool {
	if from < 0 || from+need > len(text) {
		return false
	}
	for index := from; index < from+need; index++ {
		if !class[text[index]] {
			return false
		}
	}
	return true
}

func runLength(text string, from int, class *byteClass) int {
	end := from
	for end < len(text) && class[text[end]] {
		end++
	}
	return end - from
}

func hasCaseFoldSpecials(text string) bool {
	return strings.Contains(text, "\u017f") || strings.Contains(text, "\u212a")
}

// hasKnownAPIKeyMarker 是已知前缀型密钥规则的必要条件。逐个前缀要求规则正则
// 必需的后续字符类与长度，英文散文里的 high / Asia / right 等不再放行。
func hasKnownAPIKeyMarker(text string) bool {
	jwtRunEnd := 0
	if hasCaseFoldSpecials(text) {
		return true
	}
	for index := 0; index < len(text); index++ {
		switch lowerASCII(text[index]) {
		case 's':
			// sk-ant-[A-Za-z0-9_-]{16,} 与 sk-(proj-|svcacct-)?[A-Za-z0-9_-]{20,}：
			// "sk-" 之后至少 20 个 [A-Za-z0-9_-]（前者含 "ant-" 共 20 个）。
			if matchFold(text, index, "sk-") && hasRun(text, index+3, 20, keyClass) {
				return true
			}
		case 'g':
			// gh[pousr]_[A-Za-z0-9]{20,}
			if index+3 < len(text) && lowerASCII(text[index+1]) == 'h' && text[index+3] == '_' {
				switch lowerASCII(text[index+2]) {
				case 'p', 'o', 'u', 's', 'r':
					if hasRun(text, index+4, 20, alnumClass) {
						return true
					}
				}
			}
			// github_pat_[A-Za-z0-9_]{24,}
			if matchFold(text, index, "github_pat_") && hasRun(text, index+len("github_pat_"), 24, patClass) {
				return true
			}
		case 'x':
			if matchFold(text, index, "xai-") && hasRun(text, index+4, 20, keyClass) {
				return true
			}
		case 'a':
			// AIza[0-9A-Za-z_-]{30,}
			if matchFold(text, index, "aiza") && hasRun(text, index+4, 30, keyClass) {
				return true
			}
			// A(KI|SI)A[0-9A-Z]{16}，(?i) 下为 [0-9A-Za-z]{16}
			if (matchFold(text, index, "akia") || matchFold(text, index, "asia")) && hasRun(text, index+4, 16, alnumClass) {
				return true
			}
		case 'e':
			// eyJ[A-Za-z0-9_-]{12,}\.…：字符类不含 '.'，极大连续段必须以 '.' 结束。
			if index >= jwtRunEnd && matchFold(text, index, "eyj") {
				// 同一连续段内更靠后的标记只会缩短候选，不必重复扫描到段尾。
				length := runLength(text, index+3, keyClass)
				jwtRunEnd = index + 3 + length
				if length >= 12 && jwtRunEnd < len(text) && text[jwtRunEnd] == '.' {
					return true
				}
			}
		case 'b':
			// \bBearer[ \t]+[A-Za-z0-9._~+/=-]{16,}
			if matchFold(text, index, "bearer") {
				after := index + len("bearer")
				for after < len(text) && (text[after] == ' ' || text[after] == '\t') {
					after++
				}
				if after > index+len("bearer") && hasRun(text, after, 16, bearerClass) {
					return true
				}
			}
		}
	}
	return false
}

// foldWords 在文本中无分配地查找一组 ASCII 小写词（大小写无关）。
type foldWords struct {
	first [256]bool
	words []string
}

func newFoldWords(words ...string) *foldWords {
	finder := &foldWords{words: words}
	for _, word := range words {
		finder.first[word[0]] = true
		finder.first[word[0]-32] = true
	}
	return finder
}

// anyFollowedBy 对每个命中的词尾调用 accept，任一返回 true 即整体返回 true。
func (f *foldWords) anyFollowedBy(text string, accept func(end int) bool) bool {
	for index := 0; index < len(text); index++ {
		if !f.first[text[index]] {
			continue
		}
		for _, word := range f.words {
			if matchFold(text, index, word) && accept(index+len(word)) {
				return true
			}
		}
	}
	return false
}

// followedByAssignment 判断 text[at:] 是否形如 `["']?\s*[:=]`，即变量名之后的赋值符。
func followedByAssignment(text string, at int) bool {
	if at < len(text) && (text[at] == '"' || text[at] == '\'') {
		at++
	}
	for at < len(text) && isRE2Space(text[at]) {
		at++
	}
	return at < len(text) && (text[at] == ':' || text[at] == '=')
}

var connectionAssignmentWords = newFoldWords("database_url", "dsn", "connection_string")

// hasConnectionString 对应两条来源：URI 形式 `scheme://[^/\s:@]*:[^@\s/]+@`，
// 以及 database_url / dsn / connection_string 赋值。
func hasConnectionString(text string) bool {
	if hasCaseFoldSpecials(text) {
		return hasColonOrEquals(text)
	}
	if connectionAssignmentWords.anyFollowedBy(text, func(end int) bool { return followedByAssignment(text, end) }) {
		return true
	}
	for offset := 0; ; {
		found := strings.Index(text[offset:], "://")
		if found < 0 {
			return false
		}
		at := offset + found + 3
		offset = at
		at += runLength(text, at, uriUserClass)
		if at >= len(text) || text[at] != ':' {
			continue
		}
		at++
		length := runLength(text, at, uriPassClass)
		if length > 0 && at+length < len(text) && text[at+length] == '@' {
			return true
		}
	}
}
