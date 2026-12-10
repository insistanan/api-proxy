package utils

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestTruncateErrorPayload_Limits(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantShort bool
	}{
		{"短正文原样返回（去空白）", "  upstream boom  ", false},
		{"刚好等于上限", strings.Repeat("a", ErrorPayloadLimit), false},
		{"超过上限截断", strings.Repeat("a", ErrorPayloadLimit+1), true},
		{"超大 SSE 事件截断", `{"type":"error","error":{"message":"` + strings.Repeat("x", 60000) + `"}}`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := TruncateErrorPayload(tt.input)
			if count := utf8.RuneCountInString(got); count > ErrorPayloadLimit {
				t.Fatalf("结果字符数 %d 超过上限 %d", count, ErrorPayloadLimit)
			}
			require.True(t, utf8.ValidString(got), "结果不是合法 UTF-8: %q", got)
			require.False(t, !tt.wantShort && got != strings.TrimSpace(tt.input), "未超限时不应改动正文: got %q", got)
			require.False(t, tt.wantShort && !strings.HasSuffix(got, truncateEllipsis), "截断结果应以省略号结尾: %q", got)
			require.False(t, tt.wantShort && !strings.HasPrefix(got, strings.TrimSpace(tt.input)[:16]), "截断必须保留首部用于定位: %q", got)
		})
	}
}

// 多字节字符在截断边界不能被切成非法 UTF-8。
func TestTruncateErrorPayload_Multibyte(t *testing.T) {
	input := strings.Repeat("上游错误😀", 2000)
	got := TruncateErrorPayload(input)
	require.True(t, utf8.ValidString(got), "多字节截断产生了非法 UTF-8")
	if count := utf8.RuneCountInString(got); count > ErrorPayloadLimit {
		t.Fatalf("结果字符数 %d 超过上限", count)
	}
}
