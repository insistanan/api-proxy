package converters

import (
	"context"
	"testing"
)

// BenchmarkConvertClaudeStreamToResponses 覆盖 thinking（含 signature）、文本、并行工具调用与 usage 尾包。
func BenchmarkConvertClaudeStreamToResponses(b *testing.B) {
	ctx := context.Background()
	lines := [][]byte{
		[]byte(`data: {"type":"message_start","message":{"id":"msg_b","type":"message","role":"assistant","model":"claude-sonnet-4","usage":{"input_tokens":120,"output_tokens":1}}}`),
		[]byte(`data: {"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
		[]byte(`data: {"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Let me think about weather and time."}}`),
		[]byte(`data: {"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig_abc"}}`),
		[]byte(`data: {"type":"content_block_stop","index":0}`),
		[]byte(`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`),
		[]byte(`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"I'll check "}}`),
		[]byte(`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"both for you."}}`),
		[]byte(`data: {"type":"content_block_stop","index":1}`),
		[]byte(`data: {"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"toolu_b1","name":"get_weather","input":{}}}`),
		[]byte(`data: {"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"city\":\"NYC\"}"}}`),
		[]byte(`data: {"type":"content_block_stop","index":2}`),
		[]byte(`data: {"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_b2","name":"get_time","input":{}}}`),
		[]byte(`data: {"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"tz\":\"EST\"}"}}`),
		[]byte(`data: {"type":"content_block_stop","index":3}`),
		[]byte(`data: {"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":120,"output_tokens":48,"cache_read_input_tokens":32}}`),
		[]byte(`data: {"type":"message_stop"}`),
	}
	originalReq := []byte(`{"model":"claude-sonnet-4","input":"Weather and time?","tools":[{"type":"function","name":"get_weather"},{"type":"function","name":"get_time"}]}`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var state ResponsesStreamState
		n := 0
		for _, line := range lines {
			events, err := ConvertClaudeStreamToResponses(ctx, "claude-sonnet-4", originalReq, line, &state)
			if err != nil {
				b.Fatal(err)
			}
			n += len(events)
		}
		if n == 0 {
			b.Fatal("未产出任何事件")
		}
	}
}

// BenchmarkConvertGeminiStreamToResponses 覆盖文本→工具调用的块切换与 finishReason 定稿。
func BenchmarkConvertGeminiStreamToResponses(b *testing.B) {
	ctx := context.Background()
	lines := [][]byte{
		[]byte(`data: {"candidates":[{"content":{"parts":[{"text":"I'll check "}],"role":"model"},"index":0}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":3,"totalTokenCount":123}}`),
		[]byte(`data: {"candidates":[{"content":{"parts":[{"text":"both for you."}],"role":"model"},"index":0}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":8,"totalTokenCount":128}}`),
		[]byte(`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"get_weather","args":{"city":"NYC"}}},{"functionCall":{"name":"get_time","args":{"tz":"EST"}}}],"role":"model"},"finishReason":"STOP","index":0}],"usageMetadata":{"promptTokenCount":120,"candidatesTokenCount":48,"totalTokenCount":168}}`),
	}
	originalReq := []byte(`{"model":"gemini-2.5-pro","input":"Weather and time?","tools":[{"type":"function","name":"get_weather"},{"type":"function","name":"get_time"}]}`)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var state ResponsesStreamState
		n := 0
		for _, line := range lines {
			events, err := ConvertGeminiStreamToResponses(ctx, "gemini-2.5-pro", originalReq, line, &state)
			if err != nil {
				b.Fatal(err)
			}
			n += len(events)
		}
		final, err := FinishUpstreamStreamToResponses(ResponsesUpstreamGemini, originalReq, &state)
		if err != nil {
			b.Fatal(err)
		}
		n += len(final)
		if n == 0 {
			b.Fatal("未产出任何事件")
		}
	}
}
