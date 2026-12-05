package sensitive

// findIPv4Spans 等价于 `\b(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b` 的 FindAllStringIndex。
//
// 正则在大文本上走 NFA，吞吐只有十几 MB/s；而该模式没有任何回溯余地，可以
// 直接线性判定：每段数字必须是完整的最大连续数字串且长度 1~3，前三段之后
// 紧跟 '.'，末段之后不能再接单词字符；起点要求处在 ASCII 单词边界上。
// RE2 的 \b 只认 ASCII 单词字符，UTF-8 多字节字节一律视为非单词。
// 差分测试保留原正则作为 oracle（ipv4_scan_test.go）。
func findIPv4Spans(text string) [][2]int {
	var spans [][2]int
	for index := 0; index < len(text); {
		if !isASCIIDigit(text[index]) || index > 0 && isASCIIWordByte(text[index-1]) {
			index++
			continue
		}
		end, ok := matchIPv4At(text, index)
		if !ok {
			index++
			continue
		}
		spans = append(spans, [2]int{index, end})
		index = end
	}
	return spans
}

func matchIPv4At(text string, start int) (int, bool) {
	position := start
	for octet := 0; octet < 4; octet++ {
		length := 0
		for position+length < len(text) && isASCIIDigit(text[position+length]) {
			length++
		}
		if length < 1 || length > 3 {
			return 0, false
		}
		position += length
		if octet == 3 {
			break
		}
		if position >= len(text) || text[position] != '.' {
			return 0, false
		}
		position++
	}
	if position < len(text) && isASCIIWordByte(text[position]) {
		return 0, false
	}
	return position, true
}

func isASCIIWordByte(value byte) bool {
	return value >= '0' && value <= '9' || value >= 'a' && value <= 'z' || value >= 'A' && value <= 'Z' || value == '_'
}
