package responses

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const recoveredMessage = `{"type":"response.output_item.done","output_index":1,"item":{"id":"m","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}}`

func TestStreamTerminal_RecoverOutput(t *testing.T) {
	for _, suffix := range []string{`,"output":null`, ``} {
		c := newResponsesStreamSessionCollector(1 << 16)
		defer c.reader.Release()
		for _, data := range []string{
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"r","status":"in_progress"}}`,
			`{"type":"response.content_part.added","output_index":0,"part":{"type":"reasoning_text","text":""}}`,
			`{"type":"response.reasoning_text.delta","output_index":0,"delta":"detail"}`,
			`{"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"brief"}`,
			`{"type":"response.content_part.done","output_index":0,"part":{"type":"reasoning_text","text":"detail"}}`,
			`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"r","status":"completed","encrypted_content":"opaque"}}`,
			recoveredMessage,
		} {
			c.consumeEvent("data: " + data + "\n\n")
			require.NoError(t, c.Err())
		}
		event := "event: response.completed\ndata: " + `{"type":"response.completed","response":{"status":"completed","usage":{"output_tokens":2}` + suffix + `}}` + "\n\n"
		patched, err := c.consumeTerminal(event)
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(patched, "event: response.completed\n"))
		payload, ok := singleSSEDataPayload(patched)
		require.True(t, ok)
		require.Equal(t, int64(2), gjson.Get(payload, "response.usage.output_tokens").Int())
		output := gjson.Get(payload, "response.output")
		require.Equal(t, "detail", output.Get("0.content.0.text").Str)
		require.Equal(t, "brief", output.Get("0.summary.0.text").Str)
		require.Equal(t, "opaque", output.Get("0.encrypted_content").Str)
		require.Equal(t, "ok", output.Get("1.content.0.text").Str)
		history, err := json.Marshal(c.Items())
		require.NoError(t, err)
		require.JSONEq(t, string(history), output.Raw)
	}
}

func TestStreamTerminal_RejectPartialOutput(t *testing.T) {
	for _, first := range []string{
		"",
		recoveredMessage, // 缺少第 0 项
		`{"type":"response.output_text.delta","output_index":0,"delta":"partial"}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","call_id":"c","name":"read","arguments":"{"}}`,
	} {
		c := newResponsesStreamSessionCollector(1 << 16)
		defer c.reader.Release()
		if first != "" {
			c.consumeEvent("data: " + first + "\n\n")
		}
		out, err := c.consumeTerminal(`data: {"type":"response.completed","response":{"output":null}}` + "\n\n")
		require.Error(t, err)
		require.Empty(t, out)
	}
}
