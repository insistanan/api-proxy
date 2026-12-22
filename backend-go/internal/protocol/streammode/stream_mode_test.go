package streammode

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/protocol/codec"
)

func TestStreamMode_RoundTripPreservesNativeResponse(t *testing.T) {
	for _, tc := range []struct{ protocol, body string }{
		{"claude", `{"id":"m","type":"message","role":"assistant","model":"m","content":[{"type":"thinking","thinking":"思考","signature":"sig"},{"type":"text","text":"回答","citations":[{"type":"test"}]},{"type":"tool_use","id":"call","name":"read","input":{"path":"文件"}}],"stop_reason":"tool_use","stop_sequence":null,"usage":{"input_tokens":20,"output_tokens":10,"cache_read_input_tokens":5},"unknown":"preserved"}`},
		{"openai", `{"id":"c","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"回答","reasoning_content":"思考","tool_calls":[{"id":"call","type":"function","function":{"name":"read","arguments":"{\"path\":\"文件\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":5}},"unknown":"preserved"}`},
		{"responses", `{"id":"r","object":"response","status":"completed","model":"m","output":[{"id":"rs","type":"reasoning","summary":[{"type":"summary_text","text":"思考"}],"encrypted_content":"opaque"},{"id":"msg","type":"message","status":"completed","role":"assistant","content":[{"type":"output_text","text":"回答","annotations":[]}]},{"id":"fc","type":"function_call","call_id":"call","name":"read","arguments":"{\"path\":\"文件\"}"}],"usage":{"input_tokens":20,"output_tokens":10},"unknown":"preserved"}`},
		{"gemini", `{"responseId":"g","modelVersion":"m","candidates":[{"index":0,"content":{"role":"model","parts":[{"text":"思考","thought":true},{"text":"回答","thoughtSignature":"sig"},{"functionCall":{"id":"call","name":"read","args":{"path":"文件"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":20,"candidatesTokenCount":10,"cachedContentTokenCount":5},"unknown":"preserved"}`},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			stream, err := ResponseJSONToSSE(tc.protocol, []byte(tc.body))
			require.NoError(t, err)
			result, err := ResponseSSEToJSON(context.Background(), tc.protocol, strings.NewReader(string(stream)), 1<<20)
			require.NoError(t, err)
			require.JSONEq(t, tc.body, string(result))
		})
	}
}

func TestStreamMode_CollectsIncrementalToolsThinkingAndTrailingUsage(t *testing.T) {
	body := `data: {"id":"c","model":"m","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"思"}}]}

data: {"choices":[{"index":0,"delta":{"reasoning_content":"考","tool_calls":[{"index":0,"id":"call","type":"function","function":{"name":"read","arguments":"{\"path\":"}}]}}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"文件\"}"}}]},"finish_reason":"tool_calls"}]}

data: {"choices":[],"usage":{"prompt_tokens":20,"completion_tokens":10,"prompt_tokens_details":{"cached_tokens":5}}}

data: [DONE]

`
	result, err := ResponseSSEToJSON(context.Background(), "openai", strings.NewReader(body), 1<<20)
	require.NoError(t, err)
	require.Equal(t, "思考", gjson.GetBytes(result, "choices.0.message.reasoning_content").String())
	require.Equal(t, "assistant", gjson.GetBytes(result, "choices.0.message.role").String())
	require.JSONEq(t, `{"path":"文件"}`, gjson.GetBytes(result, "choices.0.message.tool_calls.0.function.arguments").String())
	require.Equal(t, int64(5), gjson.GetBytes(result, "usage.prompt_tokens_details.cached_tokens").Int())
}

func TestStreamMode_RejectsMissingTerminalAndErrors(t *testing.T) {
	for _, tc := range []struct{ protocol, body string }{
		{"claude", "data: {\"type\":\"message_start\",\"message\":{\"id\":\"m\",\"content\":[]}}\n\n"},
		{"openai", "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"}}]}\n\ndata: [DONE]\n\n"},
		{"responses", "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r\"}}\n\n"},
		{"gemini", "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"partial\"}]}}]}\n\n"},
		{"responses", "data: {\"type\":\"response.failed\",\"response\":{\"error\":{\"message\":\"upstream failed\"}}}\n\n"},
		{"openai", "data: {\"error\":{\"message\":\"upstream failed\"}}\n\n"},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			_, err := ResponseSSEToJSON(context.Background(), tc.protocol, strings.NewReader(tc.body), 1<<20)
			require.Error(t, err)
		})
	}
	_, err := ResponseSSEToJSON(context.Background(), "openai", strings.NewReader("data: "+strings.Repeat("x", 100)+"\n\n"), 32)
	require.ErrorContains(t, err, "超过")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ResponseSSEToJSON(ctx, "openai", strings.NewReader(""), 1024)
	require.ErrorIs(t, err, context.Canceled)
}

func TestStreamMode_SeparatesMissingFinishFromUnsupportedReason(t *testing.T) {
	for _, tc := range []struct {
		stop         string
		json, stream error
	}{
		{`null`, codec.ErrInvalidResponse, codec.ErrInvalidEvent},
		{`"pause_turn"`, codec.ErrResponseConversion, codec.ErrResponseConversion},
	} {
		t.Run(tc.stop, func(t *testing.T) {
			body := `{"content":[],"stop_reason":` + tc.stop + `}`
			_, err := ResponseJSONToSSE("claude", []byte(body))
			require.ErrorIs(t, err, tc.json)
			wire := `data: {"type":"message_start","message":` + body + "}\n\ndata: {\"type\":\"message_stop\"}\n\n"
			_, streamErr := ResponseSSEToJSON(t.Context(), "claude", strings.NewReader(wire), 1024)
			require.ErrorIs(t, streamErr, tc.stream)
			if tc.json == codec.ErrResponseConversion {
				require.NotErrorIs(t, err, codec.ErrInvalidResponse)
				require.NotErrorIs(t, streamErr, codec.ErrInvalidEvent)
			}
		})
	}
}

func TestStreamMode_RequestOptions(t *testing.T) {
	body, err := SetUpstreamRequestStream([]byte(`{"model":"m","stream":true,"stream_options":{"include_usage":false}}`), "openai", false)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(body, "stream").Bool())
	require.False(t, gjson.GetBytes(body, "stream_options").Exists())
	body, err = SetUpstreamRequestStream(body, "openai", true)
	require.NoError(t, err)
	require.True(t, gjson.GetBytes(body, "stream_options.include_usage").Bool())
	body, err = SetUpstreamRequestStream(body, "gemini", true)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(body, "stream").Exists())
}

func TestStreamMode_RejectsUnfinishedBlocksAndBrokenArguments(t *testing.T) {
	for _, body := range []string{
		"data: {\"type\":\"message_start\",\"message\":{\"content\":[],\"stop_reason\":\"end_turn\"}}\n\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"partial\"}}\n\ndata: {\"type\":\"message_stop\"}\n\n",
		"data: {\"type\":\"message_start\",\"message\":{\"content\":[],\"stop_reason\":\"tool_use\"}}\n\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"tool_use\",\"id\":\"c\",\"name\":\"read\",\"input\":{}}}\n\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\"}}\n\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\ndata: {\"type\":\"message_stop\"}\n\n",
	} {
		_, err := ResponseSSEToJSON(context.Background(), "claude", strings.NewReader(body), 1<<20)
		require.Error(t, err)
	}
	_, err := ResponseSSEToJSON(context.Background(), "openai", strings.NewReader("data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c\",\"type\":\"function\",\"function\":{\"name\":\"read\",\"arguments\":\"{\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n\n"), 1<<20)
	require.Error(t, err)
}

func TestStreamMode_ResponsesTerminalWithoutOutputUsesCompletedItems(t *testing.T) {
	body := "data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":{\"id\":\"msg\",\"type\":\"message\",\"role\":\"assistant\",\"status\":\"completed\",\"content\":[{\"type\":\"output_text\",\"text\":\"answer\"}]}}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r\",\"status\":\"completed\"}}\n\n"
	result, err := ResponseSSEToJSON(context.Background(), "responses", strings.NewReader(body), 1<<20)
	require.NoError(t, err)
	require.Equal(t, "answer", gjson.GetBytes(result, "output.0.content.0.text").String())
}

func BenchmarkStreamModeCollect(b *testing.B) {
	var stream strings.Builder
	for i := 0; i < 100; i++ {
		fmt.Fprint(&stream, "data: {\"id\":\"c\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"increment\"}}]}\n\n")
	}
	fmt.Fprint(&stream, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	body := stream.String()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ResponseSSEToJSON(context.Background(), "openai", strings.NewReader(body), 1<<20); err != nil {
			b.Fatal(err)
		}
	}
}
