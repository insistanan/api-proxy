package utils

import "strings"

const truncateEllipsis = "..."

// ErrorPayloadLimit 是回显上游正文到错误与日志时的默认上限（字符数）。
// 保留首部足够定位错误类型与消息，同时避免一个几十 KB 的 SSE 事件把单条日志拉长
// （实测曾出现 64KB 的 upstream stream failed 日志行）。
const ErrorPayloadLimit = 2048

// TruncateErrorPayload 截断上游错误正文，供错误消息与日志回显使用。
// 只用于展示；分类、健康判定等仍应使用完整正文。
func TruncateErrorPayload(s string) string {
	return TruncateRunes(strings.TrimSpace(s), ErrorPayloadLimit)
}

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
