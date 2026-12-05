package sensitive

import "unicode/utf8"

// 本文件为 named_secret / high_entropy 两条赋值型凭据规则提供手写匹配，
// 替代 namedSecretPattern / highEntropyAssignmentPattern 在整段文本上的 NFA 扫描。
// 这两条正则以 (?:^|[\s,{;]) 开头，RE2 无法借字面量前缀加速，源码类文本上只有
// 十几 MB/s，是请求前检查冷路径的主要耗时。
//
// 两条模式在名称、引号、空白、赋值符之后都没有回溯余地（每个可选项的备选分支
// 都会因下一个字符类互斥而失败），因此可以以"名称起点"为锚线性判定。必须与
// 正则保持一致的语义细节：
//   - (?m)^ 只在 '\n' 之后成立（'\r' 不算）；\s 为 [\t\n\f\r ]，不含 \v；
//   - FindAll 不重叠：新匹配的起点必须 >= 上一个匹配的终点，被后置过滤否决的
//     匹配同样消耗文本，所以扫描器返回全部结构匹配，过滤留给调用方；
//   - 命名值 {6,} 以 rune 计数，高熵值 {24,} 的字符类是纯 ASCII；
//   - (?i) 会把 'ſ'(U+017F) 折叠为 s、'K'(U+212A) 折叠为 k，含这两个字符的文本
//     由调用方回退到原正则。
// 差分测试保留原正则作为 oracle（credential_scan_test.go）。

type assignmentSpan struct {
	nameStart, nameEnd   int
	valueStart, valueEnd int
}

var (
	namedValueClass  = notByteClass("\t\n\f\r \"',;}")
	namedFirstLetter = func() (class [256]bool) {
		for _, value := range []byte("pstcaPSTCA") {
			class[value] = true
		}
		return
	}()
)

func isAssignmentDelimiter(value byte) bool {
	return isRE2Space(value) || value == ',' || value == '{' || value == ';'
}

func isQuoteByte(value byte) bool { return value == '"' || value == '\'' }

// assignmentStartAllowed 判断名称起点 name 之前是否存在合法的匹配起点（文本开头或
// 分隔符，中间可夹一个引号），且该起点不早于上一个匹配的终点 prevEnd。
// (?m)^ 在 '\n' 之后成立，但 '\n' 本身就是分隔符，且上一个值的末字符不可能是
// '\n'，所以行首只需单独处理文本开头。
func assignmentStartAllowed(text string, name, prevEnd int) bool {
	anchor := name
	if name >= 1 && isQuoteByte(text[name-1]) {
		anchor = name - 1
	}
	if anchor == 0 {
		return true
	}
	return isAssignmentDelimiter(text[anchor-1]) && anchor-1 >= prevEnd
}

func skipRE2Space(text string, at int) int {
	for at < len(text) && isRE2Space(text[at]) {
		at++
	}
	return at
}

// matchAssignmentValue 匹配名称之后的 `["']?\s*[:=]\s*["']?(值)`，值为 class 中至少
// minLen 个字符（countRunes 为真时按 rune 计数，否则按字节）。
func matchAssignmentValue(text string, at int, class *byteClass, minLen int, countRunes bool) (int, int, bool) {
	position := at
	if position < len(text) && isQuoteByte(text[position]) {
		position++
	}
	position = skipRE2Space(text, position)
	if position >= len(text) || text[position] != ':' && text[position] != '=' {
		return 0, 0, false
	}
	position = skipRE2Space(text, position+1)
	if position < len(text) && isQuoteByte(text[position]) {
		position++
	}
	valueStart := position
	for position < len(text) && class[text[position]] {
		position++
	}
	length := position - valueStart
	if countRunes {
		length = utf8.RuneCountInString(text[valueStart:position])
	}
	if length < minLen {
		return 0, 0, false
	}
	return valueStart, position, true
}

// matchNamedSecretName 匹配 password|passwd|secret|token|credential|private[_-]?key|
// api[_-]?key|access[_-]?key|access[_-]?token|client[_-]?secret|aws_secret_access_key，
// 返回名称终点。各备选在同一起点上互斥，顺序无影响。
func matchNamedSecretName(text string, at int) int {
	switch lowerASCII(text[at]) {
	case 'p':
		for _, word := range []string{"password", "passwd"} {
			if matchFold(text, at, word) {
				return at + len(word)
			}
		}
		return matchSeparatedWords(text, at, "private", "key")
	case 's':
		if matchFold(text, at, "secret") {
			return at + len("secret")
		}
	case 't':
		if matchFold(text, at, "token") {
			return at + len("token")
		}
	case 'c':
		if matchFold(text, at, "credential") {
			return at + len("credential")
		}
		return matchSeparatedWords(text, at, "client", "secret")
	case 'a':
		if end := matchSeparatedWords(text, at, "api", "key"); end >= 0 {
			return end
		}
		if end := matchSeparatedWords(text, at, "access", "key"); end >= 0 {
			return end
		}
		if end := matchSeparatedWords(text, at, "access", "token"); end >= 0 {
			return end
		}
		if matchFold(text, at, "aws_secret_access_key") {
			return at + len("aws_secret_access_key")
		}
	}
	return -1
}

// matchSeparatedWords 匹配 first[_-]?second（大小写无关）。
func matchSeparatedWords(text string, at int, first, second string) int {
	if !matchFold(text, at, first) {
		return -1
	}
	position := at + len(first)
	if position < len(text) && (text[position] == '_' || text[position] == '-') {
		position++
	}
	if !matchFold(text, position, second) {
		return -1
	}
	return position + len(second)
}

// scanNamedSecretAssignments 对应 namedSecretPattern 的全部匹配（未过后置过滤）。
func scanNamedSecretAssignments(text string) []assignmentSpan {
	var spans []assignmentSpan
	prevEnd := 0
	for index := 0; index < len(text); index++ {
		if !namedFirstLetter[text[index]] || !assignmentStartAllowed(text, index, prevEnd) {
			continue
		}
		nameEnd := matchNamedSecretName(text, index)
		if nameEnd < 0 {
			continue
		}
		valueStart, valueEnd, ok := matchAssignmentValue(text, nameEnd, namedValueClass, 6, true)
		if !ok {
			continue
		}
		spans = append(spans, assignmentSpan{index, nameEnd, valueStart, valueEnd})
		prevEnd = valueEnd
		index = valueEnd - 1
	}
	return spans
}

// scanHighEntropyAssignments 对应 highEntropyAssignmentPattern 的全部匹配（未过后置过滤）。
// 名称是以 [A-Za-z_] 开头、长度 2~64 的最大标识符连续段（名称字符类与后续的
// 引号 / 空白 / 赋值符互斥，不存在取更短前缀的回溯）。
func scanHighEntropyAssignments(text string) []assignmentSpan {
	var spans []assignmentSpan
	prevEnd := 0
	for index := 0; index < len(text); index++ {
		first := text[index]
		isNameStart := first == '_' || first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z'
		if !isNameStart || !assignmentStartAllowed(text, index, prevEnd) {
			continue
		}
		nameEnd := index + 1
		for nameEnd < len(text) && assignName[text[nameEnd]] {
			nameEnd++
		}
		if length := nameEnd - index; length < 2 || length > 64 {
			index = nameEnd - 1
			continue
		}
		valueStart, valueEnd, ok := matchAssignmentValue(text, nameEnd, valueClass, 24, false)
		if !ok {
			index = nameEnd - 1
			continue
		}
		spans = append(spans, assignmentSpan{index, nameEnd, valueStart, valueEnd})
		prevEnd = valueEnd
		index = valueEnd - 1
	}
	return spans
}
