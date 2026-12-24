package converters

import (
	"context"
	"testing"
)

// BenchmarkConvertOpenAIChatToResponsesStream 覆盖 reasoning、文本、并行工具调用与 usage 尾包的完整流式转换。
func BenchmarkConvertOpenAIChatToResponsesStream(b *testing.B) {
	ctx := context.Background()
	lines := [][]byte{
		[]byte(`data: {"id":"chatcmpl-b","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Let me think about weather and time."},"finish_reason":null}]}`),
		[]byte(`data: {"id":"chatcmpl-b","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"reasoning_content":" Need two tools."},"finish_reason":null}]}`),
		[]byte(`data: {"id":"chatcmpl-b","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"content":"I'll check "},"finish_reason":null}]}`),
		[]byte(`data: {"id":"chatcmpl-b","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"content":"both for you."},"finish_reason":null}]}`),
		[]byte(`data: {"id":"chatcmpl-b","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_b1","type":"function","function":{"name":"get_weather","arguments":""}},{"index":1,"id":"call_b2","type":"function","function":{"name":"get_time","arguments":""}}]},"finish_reason":null}]}`),
		[]byte(`data: {"id":"chatcmpl-b","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}},{"index":1,"function":{"arguments":"{\"tz\":"}}]},"finish_reason":null}]}`),
		[]byte(`data: {"id":"chatcmpl-b","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"NYC\"}"}},{"index":1,"function":{"arguments":"\"EST\"}"}}]},"finish_reason":null}]}`),
		[]byte(`data: {"id":"chatcmpl-b","object":"chat.completion.chunk","created":1234567890,"model":"o1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":120,"completion_tokens":48,"total_tokens":168,"prompt_tokens_details":{"cached_tokens":32},"completion_tokens_details":{"reasoning_tokens":16}}}`),
		[]byte(`data: [DONE]`),
	}
	originalReq := []byte(`{"model":"o1","input":"Weather and time?","instructions":"Be helpful.","tools":[{"type":"function","name":"get_weather"},{"type":"function","name":"get_time"}]}`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var state ResponsesStreamState
		n := 0
		for _, line := range lines {
			n += len(ConvertOpenAIChatToResponses(ctx, "o1", originalReq, nil, line, &state))
		}
		if n == 0 {
			b.Fatal("未产出任何事件")
		}
	}
}
