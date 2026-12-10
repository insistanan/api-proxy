package utils

import (
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestTruncateRunes_Limits(t *testing.T) {
	tests := []struct {
		name  string
		input string
		limit int
		want  string
	}{
		{"不限长", "abcdef", 0, "abcdef"},
		{"负数不限长", "abcdef", -1, "abcdef"},
		{"未超限", "abc", 3, "abc"},
		{"恰好等于上限", "abcdef", 6, "abcdef"},
		{"超限时省略号计入上限", "abcdefgh", 6, "abc..."},
		{"中文按字符截断", "一二三四五六七八", 6, "一二三..."},
		{"上限不足省略号时只截取", "abcdef", 2, "ab"},
		{"上限等于省略号长度", "abcdef", 3, "abc"},
		{"空串", "", 5, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateRunes(tt.input, tt.limit)
			require.Falsef(t, got != tt.want, "TruncateRunes(%q, %d) = %q，期望 %q", tt.input, tt.limit, got, tt.want)
			require.False(t, tt.limit > 0 && utf8.RuneCountInString(got) > tt.limit, "结果 %q 超过上限 %d", got, tt.limit)
			require.True(t, utf8.ValidString(got), "结果 %q 不是合法 UTF-8", got)
		})
	}
}

func TestTruncateRunes_MultibyteBoundaries(t *testing.T) {
	samples := []struct {
		name  string
		input string
	}{
		{"2字节字符", "éàüñöПривет"},
		{"3字节中文", "你好世界测试截断边界"},
		{"4字节Emoji", "😀😁😂😃😄😅😆😉"},
		{"混合多字节", "aé中😀b测🌍c你!"},
	}

	for _, sample := range samples {
		t.Run(sample.name, func(t *testing.T) {
			runes := []rune(sample.input)
			for limit := 1; limit <= len(runes)+2; limit++ {
				got := TruncateRunes(sample.input, limit)
				require.True(t, utf8.ValidString(got), "limit=%d 时结果 %q 不是合法 UTF-8", limit, got)
				if gotRunes := utf8.RuneCountInString(got); gotRunes > limit {
					t.Fatalf("limit=%d 时结果字符数 %d 超限: %q", limit, gotRunes, got)
				}
				var want string
				switch {
				case len(runes) <= limit:
					want = sample.input
				case limit <= len(truncateEllipsis):
					want = string(runes[:limit])
				default:
					want = string(runes[:limit-len(truncateEllipsis)]) + truncateEllipsis
				}
				require.Falsef(t, got != want, "TruncateRunes(%q, %d) = %q，期望 %q", sample.input, limit, got, want)
			}
		})
	}
}
