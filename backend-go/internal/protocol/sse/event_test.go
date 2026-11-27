package sse

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestEventEncode(t *testing.T) {
	event := Event{Name: "response.output_text.delta", Payload: ResponsesTextDelta{
		Type: "response.output_text.delta", SequenceNumber: 1, ItemID: "msg_1",
		OutputIndex: 0, ContentIndex: 0, Delta: "hi",
	}}
	want := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"sequence_number\":1,\"item_id\":\"msg_1\",\"output_index\":0,\"content_index\":0,\"delta\":\"hi\"}\n\n"
	if got := event.Encode(); got != want {
		t.Fatalf("编码结果不符:\n got: %q\nwant: %q", got, want)
	}
}

func TestEncodeAll(t *testing.T) {
	if got := EncodeAll(nil); got != nil {
		t.Fatalf("空序列应返回 nil，实际 %v", got)
	}
	events := []Event{
		{Name: "response.created", Payload: ResponsesLifecycle{Type: "response.created", SequenceNumber: 1, Response: map[string]any{"id": "r"}}},
		{Name: "response.in_progress", Payload: ResponsesLifecycle{Type: "response.in_progress", SequenceNumber: 2, Response: map[string]any{"id": "r"}}},
	}
	encoded := EncodeAll(events)
	if len(encoded) != 2 {
		t.Fatalf("应编码 2 个事件，实际 %d", len(encoded))
	}
	for i, got := range encoded {
		const sep = "\ndata: "
		nameIdx := strings.Index(got, sep)
		if !strings.HasPrefix(got, "event: ") || nameIdx < 0 || !strings.HasSuffix(got, "\n\n") {
			t.Fatalf("事件 %d 缺少 SSE 帧格式: %q", i, got)
		}
		if name := got[len("event: "):nameIdx]; name != events[i].Name {
			t.Fatalf("事件 %d 名称应为 %s，实际 %s", i, events[i].Name, name)
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(got[nameIdx+len(sep):len(got)-2]), &payload); err != nil {
			t.Fatalf("事件 %d 载荷不是合法 JSON: %v", i, err)
		}
	}
}
