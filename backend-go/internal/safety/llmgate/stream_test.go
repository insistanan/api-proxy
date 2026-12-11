package llmgate

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestCollectStream_TextTimingUsageAndCompletion(t *testing.T) {
	for _, tc := range []struct{ name, protocol, body string }{
		{"responses", "responses", "data: " + `{"type":"response.created","response":{"id":"r","model":"gpt-5","status":"in_progress"}}` + "\n\ndata: " + `{"type":"response.output_text.delta","output_index":0,"content_index":0,"delta":"hello"}` + "\n\ndata: " + `{"type":"response.completed","response":{"id":"r","status":"completed","usage":{"input_tokens":17,"output_tokens":2,"input_tokens_details":{"cached_tokens":5}}}}` + "\n\n"},
		{"gemini", "gemini", "data: " + `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":17,"candidatesTokenCount":2,"cachedContentTokenCount":5,"totalTokenCount":19}}` + "\n\n"},
		{"claude", "claude", "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":12,\"cache_read_input_tokens\":5}}}\n\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":2}}\n\ndata: {\"type\":\"message_stop\"}\n\n"},
		{"chat", "openai", "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":17,\"completion_tokens\":2,\"prompt_tokens_details\":{\"cached_tokens\":5}}}\n\ndata: [DONE]\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			trace := &callLogContext{}
			response := &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))}
			result, err := collectStream(context.Background(), response, tc.protocol, trace, time.Now().Add(-time.Second))
			require.NoError(t, err)
			require.Equal(t, "hello", types.ClaudeResponseText(result))
			require.GreaterOrEqual(t, trace.firstTokenMs, int64(1000))
			require.Equal(t, 2, result.Usage.OutputTokens)
			require.Equal(t, 5, result.Usage.CacheReadInputTokens)
		})
	}
}

func TestCollectStream_RejectsMissingTerminalAndDoesNotTimeThinking(t *testing.T) {
	trace := &callLogContext{}
	response := &http.Response{Body: io.NopCloser(strings.NewReader("data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"private\"}}\n\n"))}
	_, err := collectStream(context.Background(), response, "claude", trace, time.Now())
	require.Error(t, err)
	require.Zero(t, trace.firstTokenMs)
}

func TestCollectStream_RejectsErrorAfterText(t *testing.T) {
	response := &http.Response{Body: io.NopCloser(strings.NewReader("data: " + `{"type":"content_block_delta","delta":{"type":"text_delta","text":"partial"}}` + "\n\ndata: " + `{"type":"error","error":{"type":"overloaded_error","message":"busy"}}` + "\n\n"))}
	_, err := collectStream(context.Background(), response, "claude", &callLogContext{}, time.Now())
	require.Error(t, err)
}
