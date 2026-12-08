package converters

import (
	"strings"
	"testing"
)

func BenchmarkChannelReasoningLargeHistory(b *testing.B) {
	body := []byte(`{"model":"m","messages":[{"role":"user","content":"` + strings.Repeat("history ", 65536) + `"}],"thinking":{},"reasoning_effort":"high","reasoning":{"effort":"high","summary":"auto"},"output_config":{"effort":"high"},"generationConfig":{"thinkingConfig":{},"temperature":1}}`)
	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		if _, err := RemoveRequestReasoningParameters(body); err != nil {
			b.Fatal(err)
		}
	}
}
