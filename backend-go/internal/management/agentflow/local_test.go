package agentflow

import (
	"bytes"
	"crypto/rand"
	"errors"
	"testing"
)

func TestLocalReceiptLookupIsReadOnly(t *testing.T) {
	f := newFlowFixture(t)
	ctx := t.Context()
	source := f.native(t, relayPlan())
	body := connectRequest{ID: rand.Text(), Title: "编排登记", Plan: relayPlan()}
	request := localEnvelope{Version: LocalProtocol, Action: "connect", Body: streamJSON(t, body), Lookup: true}
	if _, err := f.HandleLocal(ctx, source, streamJSON(t, request)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("查询未登记的请求应返回未找到，%v", err)
	}
	if runs, err := f.ListRuns(ctx, 100); err != nil || len(runs) != 0 {
		t.Fatalf("只读查询创建了运行，%v", err)
	}
	request.Lookup = false
	receipt, err := f.HandleLocal(ctx, source, streamJSON(t, request))
	if err != nil || receipt.RunID != "skill-"+body.ID || receipt.Turn == "" || receipt.Status != "registered" {
		t.Fatalf("登记回执无效 %+v，%v", receipt, err)
	}
	request.Lookup = true
	if found, err := f.HandleLocal(ctx, source, streamJSON(t, request)); err != nil || found != receipt {
		t.Fatalf("未取回原登记回执 %+v，%v", found, err)
	}
	body.Title = "其他内容"
	request.Body = streamJSON(t, body)
	if _, err := f.HandleLocal(ctx, source, streamJSON(t, request)); !errors.Is(err, ErrConflict) {
		t.Fatalf("登记编号被复用于其他内容，%v", err)
	}
	feedback := feedbackBody{RunID: receipt.RunID, TurnID: receipt.Turn, EventID: rand.Text(), Text: "仅用于测试的交付正文"}
	request = localEnvelope{Version: LocalProtocol, Action: FeedbackFinish, Body: streamJSON(t, feedback), Lookup: true}
	if _, err := f.HandleLocal(ctx, source, streamJSON(t, request)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("只读查询写入了交付，%v", err)
	}
	request.Lookup = false
	accepted, err := f.HandleLocal(ctx, source, streamJSON(t, request))
	if err != nil || accepted.EventID != feedback.EventID || accepted.Status != "accepted" || bytes.Contains(streamJSON(t, accepted), []byte(feedback.Text)) {
		t.Fatalf("反馈回执无效 %+v，%v", accepted, err)
	}
	before := f.read(t, receipt.RunID)
	request.Lookup = true
	if found, err := f.HandleLocal(ctx, source, streamJSON(t, request)); err != nil || found != accepted {
		t.Fatalf("未取回原反馈回执 %+v，%v", found, err)
	}
	wrong := source
	wrong.MessageID = "msg_another"
	if _, err := f.HandleLocal(ctx, wrong, streamJSON(t, request)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("其他消息查询到交付，%v", err)
	}
	feedback.Text = "另一份交付"
	request.Body = streamJSON(t, feedback)
	if _, err := f.HandleLocal(ctx, source, streamJSON(t, request)); !errors.Is(err, ErrConflict) {
		t.Fatalf("冲突内容得到同一回执，%v", err)
	}
	if after := f.read(t, receipt.RunID); after.Revision != before.Revision || after.EventCount != before.EventCount {
		t.Fatal("查询修改了运行或事件")
	}
}

func TestLocalProtocolRejectsExternalControlAndForgedSource(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, relayPlan())
	for _, raw := range []string{
		`{"version":0,"action":"connect","body":{}}`,
		`{"version":1,"action":"interrupt","body":{}}`,
		`{"version":1,"action":"connect","sessionId":"ses_external","body":{}}`,
		`{"version":1,"action":"connect","body":{"id":"request-123456789","title":"计划","approved":true}}`,
		`{"version":1,"action":"finish","body":{"runId":"run","turn":"turn","eventId":"event","text":"完成","messageId":"msg_external"}}`,
		`{"version":1,"action":"progress","body":{"kind":"fail","text":"内容"}}`,
	} {
		if _, err := f.HandleLocal(t.Context(), source, []byte(raw)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("接受了无效请求 %s，%v", raw, err)
		}
	}
}
