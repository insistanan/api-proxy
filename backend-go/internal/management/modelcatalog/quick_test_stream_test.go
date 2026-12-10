package modelcatalog

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQuickTestWriter_AllProtocols(t *testing.T) {
	for _, tc := range []struct{ protocol, input, response string }{
		{"chat", `{}`, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"completion_tokens\":5}}\n\ndata: [DONE]\n\n"},
		{"messages", `{}`, "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello\"}}\n\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":5}}\n\ndata: {\"type\":\"message_stop\"}\n\n"},
		{"responses", `{}`, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"output_tokens\":5}}}\n\n"},
		{"gemini", `{}`, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hello\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"candidatesTokenCount\":5}}\n\n"},
		{"images", `{}`, `{"data":[{"url":"https://example.com/image.png"}]}`},
		{"embeddings", `{"input":["a"]}`, `{"data":[{"index":0,"embedding":[1,0]}]}`},
		{"decisions", `{"questions":{"result":{"criteria":{"yes":"yes","no":"no"}}}}`, `{"answers":{"result":{"type":"choice","choice":"yes"}}}`},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			input := QuickTestInput{Kind: "message", Body: json.RawMessage(tc.input)}
			writer := NewQuickTestWriter(tc.protocol, input, nil)
			contentType := "text/event-stream"
			if tc.protocol == "images" || tc.protocol == "embeddings" || tc.protocol == "decisions" {
				contentType = "application/json"
			}
			writer.Header().Set("Content-Type", contentType)
			// 逐字节写入，覆盖事件与 UTF-8 之外的任意传输分块边界。
			for _, value := range []byte(tc.response) {
				_, err := writer.Write([]byte{value})
				require.NoError(t, err)
			}
			result, err := writer.Finish()
			require.NoError(t, err)
			require.Equal(t, "passed", result.Status)
			require.GreaterOrEqual(t, result.Telemetry.TotalMs, float64(0))
			if contentType == "text/event-stream" {
				require.Equal(t, "hello", result.Text)
				require.NotNil(t, result.Telemetry.TTFTMs)
				require.Equal(t, int64(5), *result.Telemetry.OutputTokens)
			} else {
				require.JSONEq(t, tc.response, string(result.Raw))
			}
		})
	}
}

func TestQuickTestWriter_RejectsIncompleteOrInvalidReplies(t *testing.T) {
	for _, response := range []string{
		"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\ndata: [DONE]\n\n",
		"data: {\"choices\":[{\"delta\":{\"content\":\"partial\"},\"finish_reason\":\"length\"}]}\n\n",
		"data: {\"error\":{\"message\":\"failed\"}}\n\n",
	} {
		writer := NewQuickTestWriter("chat", QuickTestInput{Kind: "message"}, nil)
		writer.Header().Set("Content-Type", "text/event-stream")
		_, writeErr := writer.Write([]byte(response))
		_, finishErr := writer.Finish()
		require.True(t, writeErr != nil || finishErr != nil)
	}
}

func TestQuickTestWriter_ValidatesToolArguments(t *testing.T) {
	writer := NewQuickTestWriter("chat", QuickTestInput{Kind: "tools", ToolName: "create_ticket", Expected: json.RawMessage(`{"title":"T-1","priority":2}`)}, nil)
	writer.Header().Set("Content-Type", "text/event-stream")
	_, err := writer.Write([]byte("data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"create_ticket\",\"arguments\":\"{\\\"title\\\":\\\"T-1\\\",\\\"priority\\\":2}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n"))
	require.NoError(t, err)
	result, err := writer.Finish()
	require.NoError(t, err)
	require.Equal(t, "passed", result.Status)
	require.Nil(t, result.Telemetry.TTFTMs)
}

func TestQuickTestWriter_RejectsUnusableImages(t *testing.T) {
	for _, response := range []string{
		`{"data":[{"url":"not-an-image-url"}]}`,
		`{"data":[{"b64_json":"invalid base64","output_format":"png"}]}`,
		`{"data":[{"b64_json":"aGVsbG8="}]}`,
	} {
		writer := NewQuickTestWriter("images", QuickTestInput{Kind: "images", Body: json.RawMessage(`{}`)}, nil)
		_, err := writer.Write([]byte(response))
		require.NoError(t, err)
		_, err = writer.Finish()
		require.Error(t, err)
	}
}
