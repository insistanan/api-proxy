package utils

import (
	"strings"
	"testing"
	"unicode/utf8"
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
			if !utf8.ValidString(got) {
				t.Fatalf("结果不是合法 UTF-8: %q", got)
			}
			if !tt.wantShort && got != strings.TrimSpace(tt.input) {
				t.Fatalf("未超限时不应改动正文: got %q", got)
			}
			if tt.wantShort && !strings.HasSuffix(got, truncateEllipsis) {
				t.Fatalf("截断结果应以省略号结尾: %q", got)
			}
			if tt.wantShort && !strings.HasPrefix(got, strings.TrimSpace(tt.input)[:16]) {
				t.Fatalf("截断必须保留首部用于定位: %q", got)
			}
		})
	}
}

// 多字节字符在截断边界不能被切成非法 UTF-8。
func TestTruncateErrorPayload_Multibyte(t *testing.T) {
	input := strings.Repeat("上游错误😀", 2000)
	got := TruncateErrorPayload(input)
	if !utf8.ValidString(got) {
		t.Fatalf("多字节截断产生了非法 UTF-8")
	}
	if count := utf8.RuneCountInString(got); count > ErrorPayloadLimit {
		t.Fatalf("结果字符数 %d 超过上限", count)
	}
}
