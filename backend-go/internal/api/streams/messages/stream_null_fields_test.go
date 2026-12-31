package messages

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNormalizeMessageEvent_OnlyUnusedNulls(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"type":"message_start","message":{"stop_reason":null},"delta":null,"content_block":null,"extra":null}`, `{"type":"message_start","message":{"stop_reason":null},"extra":null}`},
		{`{"type":"content_block_start","message":null,"content_block":{"type":"tool_use","input":{"value":null}},"delta":null}`, `{"type":"content_block_start","content_block":{"type":"tool_use","input":{"value":null}}}`},
		{`{"type":"content_block_delta","index":0,"message":null,"delta":{"type":"text_delta","text":"null"}}`, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"null"}}`},
		{`{"type":"content_block_stop","index":0,"content_block":null,"delta":null,"message":null}`, `{"type":"content_block_stop","index":0}`},
		{`{"type":"message_delta","delta":null,"message":null}`, `{"type":"message_delta","delta":null}`},
		{`{"type":"message_stop","message":null,"delta":null}`, `{"type":"message_stop"}`},
		{`{"type":"extension","message":null}`, `{"type":"extension","message":null}`},
	} {
		event, err := normalizeMessageEvent("id: 7\ndata: " + tc.input + "\n\n")
		require.NoError(t, err)
		require.Equal(t, "id: 7\ndata: "+tc.want+"\n\n", event)
	}
}

func BenchmarkNormalizeMessageEvent(b *testing.B) {
	for name, event := range map[string]string{
		"native": "data: " + `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}` + "\n\n",
		"nulls":  "data: " + `{"type":"content_block_delta","index":0,"message":null,"content_block":null,"delta":{"type":"text_delta","text":"hello"}}` + "\n\n",
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := normalizeMessageEvent(event); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
