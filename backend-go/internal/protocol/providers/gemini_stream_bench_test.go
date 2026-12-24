package providers

import "testing"

func BenchmarkGeminiToClaudeStreamProcessChunk(b *testing.B) {
	chunks := []string{
		`{"model":"gemini-2.5-pro","candidates":[{"content":{"parts":[{"text":"thinking","thought":true}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"Hello, "}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"world. Let me run a tool."}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"id":"call_1","name":"run","args":{"cmd":"ls","cwd":"/tmp"}}}]}}]}`,
		`{"candidates":[{"content":{"parts":[]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":40,"thoughtsTokenCount":8}}`,
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		state := newGeminiToClaudeStreamState()
		for _, chunk := range chunks {
			state.ProcessChunk(chunk)
		}
		if state.streamError != nil {
			b.Fatal(state.streamError)
		}
		state.Finish()
	}
}
