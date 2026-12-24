package providers

import "testing"

// BenchmarkChatToClaudeStreamFragmentedTool 覆盖工具名分片与原始大整数参数的定稿交付。
func BenchmarkChatToClaudeStreamFragmentedTool(b *testing.B) {
	lines := []string{
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call","function":{"name":"re","arguments":"{\"n\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"ad","arguments":"9007199254740993}"}}]},"finish_reason":"tool_calls"}]}`,
		`data: [DONE]`,
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		state := newChatToClaudeStreamState()
		for _, line := range lines {
			state.ProcessLine(line)
		}
		if state.Failed() || !state.messageStopEmitted {
			b.Fatalf("工具流未正常完成: %v", state.streamError)
		}
	}
}

// BenchmarkChatToClaudeStreamProcessLine 覆盖 reasoning、文本、并行工具调用、finish_reason、usage 尾包与 [DONE]。
func BenchmarkChatToClaudeStreamProcessLine(b *testing.B) {
	lines := []string{
		`data: {"id":"chatcmpl-b","model":"o1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Let me think about weather and time."},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-b","model":"o1","choices":[{"index":0,"delta":{"reasoning_content":" Need two tools."},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-b","model":"o1","choices":[{"index":0,"delta":{"content":"I'll check "},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-b","model":"o1","choices":[{"index":0,"delta":{"content":"both for you."},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-b","model":"o1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_b1","type":"function","function":{"name":"get_weather","arguments":""}},{"index":1,"id":"call_b2","type":"function","function":{"name":"get_time","arguments":""}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-b","model":"o1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":\"NYC\"}"}},{"index":1,"function":{"arguments":"{\"tz\":\"EST\"}"}}]},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-b","model":"o1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`data: {"id":"chatcmpl-b","model":"o1","choices":[],"usage":{"prompt_tokens":120,"completion_tokens":48,"total_tokens":168,"prompt_tokens_details":{"cached_tokens":32}}}`,
		`data: [DONE]`,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		state := newChatToClaudeStreamState()
		n := 0
		for _, line := range lines {
			n += len(state.ProcessLine(line))
		}
		if state.Failed() {
			b.Fatalf("流转换失败: %v", state.streamError)
		}
		if n == 0 {
			b.Fatal("未产出任何事件")
		}
	}
}
