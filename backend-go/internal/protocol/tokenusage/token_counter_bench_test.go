package tokenusage

import (
	"strings"
	"testing"
)

func BenchmarkRequestTokenEstimation(b *testing.B) {
	text := strings.Repeat("Hello 世界 ", 256)
	for _, tc := range []struct {
		name     string
		body     string
		estimate func([]byte) int
	}{
		{"messages", `{"system":"instructions","messages":[{"role":"user","content":[{"type":"text","text":"` + text + `"},{"type":"image","source":{"type":"base64","data":"AAAA"}}]}],"tools":[{"name":"search"}]}`, EstimateRequestTokens},
		{"responses", `{"instructions":"instructions","input":[{"type":"message","content":"` + text + `"},{"type":"function_call","name":"search","arguments":"{}"},{"type":"reasoning","summary":[{"text":"thinking"}],"encrypted_content":"opaque"}],"tools":[{"type":"function","name":"search"}]}`, EstimateResponsesRequestTokens},
	} {
		b.Run(tc.name, func(b *testing.B) {
			body := []byte(tc.body)
			b.ReportAllocs()
			for b.Loop() {
				if tc.estimate(body) == 0 {
					b.Fatal("估算结果为空")
				}
			}
		})
	}
}
