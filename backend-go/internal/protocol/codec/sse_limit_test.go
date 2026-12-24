package codec

import (
	"bufio"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestSSEEventLimit_ContextAndFragmentedLines(t *testing.T) {
	ctx := WithSSEEventLimit(t.Context(), 1<<20)
	if SSEEventLimit(ctx) != DefaultMaxSSEEventBytes {
		t.Fatal("小请求不应压低通用 SSE 事件上限")
	}
	ctx = WithSSEEventLimit(ctx, 96<<20)
	if SSEEventLimit(ctx) != 96<<20 {
		t.Fatal("大请求应传递更大的事件预算")
	}
	text := strings.Repeat("文", 32768)
	wire := "event: delta\r\ndata: " + text + "\r\ndata:\r\ndata: end\r\n\r\n"
	br := bufio.NewReaderSize(strings.NewReader(wire), 31)
	event, err := ReadSSEEventWithLimit(ctx, br, int64(len(wire)))
	if err != nil || event.Raw != wire || event.Data != text+"\n\nend" || event.Name != "delta" {
		t.Fatalf("长行合并失败: name=%q len=%d err=%v", event.Name, len(event.Data), err)
	}
}

func TestReadBoundedSSEData_CancelDiscardsPartialEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	br := bufio.NewReader(strings.NewReader("data: partial\ndata: rest\n\n"))
	event, err := ReadBoundedSSEData(ctx, br, 128, func(string) bool {
		cancel()
		return true
	})
	if !errors.Is(err, context.Canceled) || event != (SSEEvent{}) {
		t.Fatalf("取消时不可返回半帧: event=%+v err=%v", event, err)
	}
}

func TestSSEEventLimit_EntireFrame(t *testing.T) {
	for _, wire := range []string{"data: " + strings.Repeat("x", 8192), "data: a\r\ndata: b\r\n\r\n", strings.Repeat(": ping\n", 5) + "\n"} {
		r := NewSSEEventReaderWithLimit(t.Context(), strings.NewReader(wire), int64(len(wire)-1))
		if r.Scan() || !errors.Is(r.Err(), ErrResponseLimit) || r.Event().Raw != "" {
			t.Fatalf("超限帧不能交付，err=%v", r.Err())
		}
		r.Release()
	}
	const frame = "data: {}\n\n"
	r := NewSSEEventReaderWithLimit(t.Context(), strings.NewReader(frame+frame), int64(len(frame)))
	defer r.Release()
	for i := range 2 {
		if !r.Scan() {
			t.Fatalf("第 %d 帧未能按独立预算读取: %v", i+1, r.Err())
		}
	}
	if r.Scan() || r.Err() != nil {
		t.Fatalf("第二帧后应正常结束: %v", r.Err())
	}
	ignored := bufio.NewReader(strings.NewReader(strings.Repeat(":", 1<<20+1)))
	if _, err := ReadBoundedSSEData(t.Context(), ignored, 32, func(string) bool { return false }); !errors.Is(err, ErrResponseLimit) {
		t.Fatalf("忽略的字段仍需计入原始帧预算: %v", err)
	}
}
