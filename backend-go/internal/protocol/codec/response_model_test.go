package codec

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResponseModel_JSONBeforeConversion(t *testing.T) {
	for _, tc := range []struct{ protocol, body, want string }{
		{"claude", `{"model":" chat-a "}`, "chat-a"},
		{"openai", `{"model":"vendor/chat-b","choices":[]}`, "vendor/chat-b"},
		{"responses", `{"output":[{"model":"tool"}],"model":"chat-c","error":null}`, "chat-c"},
		{"openai", `{"model":"echo","error":{"message":"unavailable"}}`, ""},
		{"claude", `{"type":"error","model":"echo"}`, ""},
		{"gemini", `{"model":"ignored","modelVersion":"gemini-d"}`, "gemini-d"},
		{"gemini", `{"model":"ignored"}`, ""},
		{"openai", `{"choices":[{"message":{"model":"tool"}}]}`, ""},
		{"claude", `{"model":42}`, ""},
		{"responses", `{"model":"broken"`, ""},
		{"openai", `{"model":"a\nb"}`, ""},
		{"openai", `{"model":"` + strings.Repeat("a", 257) + `"}`, ""},
	} {
		ctx, observer := WithResponseModelObserver(t.Context(), tc.protocol, false)
		ObserveUpstreamJSON(ctx, []byte(tc.body))
		observeUpstreamEvent(ctx, SSEEvent{Data: `{"model":"synthetic"}`})
		model, conflict := observer.Snapshot()
		require.Equal(t, tc.want, model, tc.body)
		require.False(t, conflict)
	}
}

func TestResponseModel_OriginalStreamDeclarations(t *testing.T) {
	for _, tc := range []struct {
		protocol, wire, want string
		conflict             bool
	}{
		{"claude", "event: message_start\r\ndata: {\"type\":\"message_start\",\r\ndata: \"message\":{\"model\":\"m\"}}\r\n\r\n", "m", false},
		{"claude", `data: {"type":"content_block_delta","message":{"model":"ignored"}}`, "", false},
		{"claude", `data: {"type":"message_start","message":{"model":"one"}}`, "one", false},
		{"openai", `data: {"m\u006fdel":"escaped"}`, "escaped", false},
		{"openai", `data: {"choices":[{"delta":{"model":"ignored"}}]}

data: {"model":"one"}

data: {"model":" ONE "}

data: [DONE]

`, "one", false},
		{"openai", `data: {"model":"first"}

data: {"model":"other"}

`, "first", true},
		{"openai", `data: {"model":"first"}

data: {"model":"echo","error":{"message":"unavailable"}}`, "first", false},
		{"gemini", `event: error
data: {"modelVersion":"echo"}`, "", false},
		{"responses", `data: {"type":"error","model":"echo"}`, "", false},
		{"responses", `data: {"type":"response.completed","response":{"model":"final","error":null}}`, "final", false},
		{"responses", `data: {"type":"response.failed","response":{"model":"final","error":{"code":"failed"}}}`, "final", false},
		{"responses", `data: {"type":"response.created","response":{"model":"start"}}

event: response.completed
data: {"response":{"model":"final"}}`, "final", true},
		{"responses", `data: {"type":"response.created","response":{"model":"start"}}

data: {"type":"response.completed","response":{"model":"broken"}`, "start", false},
		{"responses", `data: {"type":"response.incomplete","response":{"model":"final"}}`, "final", false},
		{"responses", `data: {"type":"response.completed","model":"compat"}`, "compat", false},
		{"responses", `data: {"type":"response.completed","model":"outer","response":{"model":"inner"}}`, "inner", false},
		{"gemini", `data: {"modelVersion":"first"}

data: {"modelVersion":"other"}`, "first", true},
		{"gemini", `data: {"candidates":[{"content":{"role":"model"}}],"modelVersion":"gemini-a"}`, "gemini-a", false},
	} {
		ctx, observer := WithResponseModelObserver(t.Context(), tc.protocol, true)
		reader := NewSSEEventReader(ctx, strings.NewReader(tc.wire))
		var raw strings.Builder
		for reader.Scan() {
			raw.WriteString(reader.Event().Raw)
		}
		require.NoError(t, reader.Err())
		reader.Release()
		require.Equal(t, tc.wire, raw.String())
		ObserveUpstreamJSON(ctx, []byte(`{"model":"synthetic"}`))
		model, conflict := observer.Snapshot()
		require.Equal(t, tc.want, model, tc.wire)
		require.Equal(t, tc.conflict, conflict, tc.wire)
	}
}

func BenchmarkResponseModelStream(b *testing.B) {
	for _, tc := range []struct{ protocol, data string }{
		{"responses", `{"type":"response.output_text.delta","delta":"hello"}`},
		{"openai", `{"model":"chat-a","choices":[{"delta":{"content":"hello"}}]}`},
		{"gemini", `{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}],"modelVersion":"gemini-a"}`},
	} {
		b.Run(tc.protocol, func(b *testing.B) {
			ctx, _ := WithResponseModelObserver(b.Context(), tc.protocol, true)
			event := SSEEvent{Data: tc.data}
			observeUpstreamEvent(ctx, event)
			b.ReportAllocs()
			for b.Loop() {
				observeUpstreamEvent(ctx, event)
			}
		})
	}
}
