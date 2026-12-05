package utils

const truncateEllipsis = "..."

// TruncateRunes 按 rune 截断字符串，结果连同末尾省略号不超过 limit 个字符。
// limit <= 0 表示不限长；limit 小于等于省略号长度时只截取前 limit 个字符。
func TruncateRunes(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	keep := limit - len(truncateEllipsis)
	if keep <= 0 {
		keep = limit
	}
	count, cut := 0, len(s)
	for index := range s {
		if count == keep {
			cut = index
		}
		if count == limit {
			if keep == limit {
				return s[:cut]
			}
			return s[:cut] + truncateEllipsis
		}
		count++
	}
	return s
}
