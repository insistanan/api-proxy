package claudesdk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

type controlBuffer struct{ bytes.Buffer }

func (*controlBuffer) Close() error { return nil }

func TestClaudeMCP_AdvertisesOneToolAndRejectsOtherServers(t *testing.T) {
	var out controlBuffer
	s := &claudeSession{stdin: &out, flow: newFlowBridge("scope", nil)}
	t.Cleanup(s.close)
	for _, tc := range []struct{ server, message, want string }{
		{flowServer, `{"method":"initialize","id":1,"params":{"protocolVersion":"2025-06-18"}}`, `"protocolVersion":"2025-06-18"`},
		{flowServer, `{"method":"notifications/initialized"}`, `"result":{}`},
		{flowServer, `{"method":"tools/list","id":"list"}`, `"name":"report"`},
		{flowServer, `{"method":"tools/call","id":3,"params":{"name":"append"}}`, `"code":-32602`},
		{"other", `{"method":"tools/list","id":4}`, `"behavior":"deny"`},
	} {
		out.Reset()
		s.replyControl("wire", []byte(`{"request":{"subtype":"mcp_message","server_name":"`+tc.server+`","message":`+tc.message+`}}`))
		s.replies.Wait()
		if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), tc.want) || !strings.Contains(out.String(), `"request_id":"wire"`) {
			t.Fatalf("控制回执不符：%s", out.String())
		}
	}
}

func TestClaudeMCP_BindsFeedbackToRegisteredTurn(t *testing.T) {
	turn := &turnRecord{MessageID: "msg_apxf_1", Prompt: "只读分析", PreviousIdle: "prior"}
	s := &claudeSession{id: "session", workspace: t.TempDir(), turns: map[string]*turnRecord{turn.MessageID: turn}, activeMsgID: turn.MessageID}
	var calls []string
	s.flow = newFlowBridge("scope", func(_ context.Context, source agentflow.LocalSource, raw []byte) (agentflow.LocalReceipt, error) {
		if source.SessionID != s.id || source.MessageID != turn.MessageID || source.Prompt != turn.Prompt || source.Scope != "scope" || source.PreviousIdle != "prior" {
			t.Fatalf("来源不符：%+v", source)
		}
		var request struct {
			Action string
			Body   struct{ ID, RunID, Turn, EventID, Text string }
		}
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, string(raw))
		if request.Action == "connect" && request.Body.ID != "" {
			return agentflow.LocalReceipt{Status: "registered", RunID: "run", Turn: "current"}, nil
		}
		if request.Action != "finish" || request.Body.RunID != "run" || request.Body.Turn != "current" || request.Body.Text != "成果" || request.Body.EventID == "" {
			t.Fatalf("反馈未使用受管身份：%s", raw)
		}
		return agentflow.LocalReceipt{Status: "accepted"}, nil
	})
	t.Cleanup(s.close)
	for _, raw := range []string{`{"action":"append"}`, `{"action":"connect","sessionId":"other"}`, `{"action":"finish","turn":"current","text":"成果"}`} {
		if _, err := s.report(turn, []byte(raw)); err == nil {
			t.Fatalf("不应受理：%s", raw)
		}
	}
	for _, raw := range []string{`{"action":"connect"}`, `{"action":"finish","turn":"current","text":"成果"}`} {
		for range 2 {
			if _, err := s.report(turn, []byte(raw)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(calls) != 4 || calls[0] != calls[1] || calls[2] != calls[3] {
		t.Fatal("相同请求生成了不同身份")
	}
	if _, err := s.report(turn, []byte(`{"action":"finish","turn":"old","text":"成果"}`)); !errors.Is(err, agentflow.ErrConflict) {
		t.Fatalf("跨轮反馈未被拒绝：%v", err)
	}
	s.activeMsgID = "next"
	if _, err := s.report(turn, []byte(`{"action":"connect"}`)); !errors.Is(err, agentflow.ErrConflict) {
		t.Fatalf("过期调用被改绑到新轮次：%v", err)
	}
}

func TestClaudeMCP_HistoryUsesRegisteredIdentity(t *testing.T) {
	turn := &turnRecord{MessageID: "msg_apxf_1", Registration: agentflow.LocalReceipt{Status: "registered", RunID: "run", Turn: "current"}}
	s := &claudeSession{id: "session", workspace: t.TempDir(), turns: map[string]*turnRecord{turn.MessageID: turn}, activeMsgID: turn.MessageID}
	calls := 0
	s.flow = newFlowBridge("scope", func(_ context.Context, src agentflow.LocalSource, raw []byte) (agentflow.LocalReceipt, error) {
		calls++
		var wire struct {
			Action string
			Body   map[string]any
		}
		if err := json.Unmarshal(raw, &wire); err != nil || wire.Action != "history" || wire.Body["runId"] != "run" || wire.Body["turn"] != "current" || wire.Body["eventId"] != nil || src.MessageID != turn.MessageID {
			t.Fatal(string(raw))
		}
		return agentflow.LocalReceipt{Status: "history", RunID: "run", Turn: "current", History: &agentflow.HistoryPage{Source: "start", Mode: "delivery", Done: true}}, nil
	})
	t.Cleanup(s.close)
	if _, err := s.report(turn, []byte(`{"action":"history","turn":"current","source":"start","mode":"delivery"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.report(turn, []byte(`{"action":"history","turn":"old","source":"start","mode":"delivery"}`)); err == nil || calls != 1 {
		t.Fatal("旧轮次历史未拒绝")
	}
}

func TestClaudeTranscript_RequiresBoundaryAndIgnoresRecoveredError(t *testing.T) {
	ws := t.TempDir()
	world := newMockClaudeWorld(t, ws)
	d := world.newDriver(t)
	req := agentflow.ObserveRequest{SessionID: "session", Workspace: ws, MessageID: "msg_apxf_1"}
	appendItem := func(item map[string]any) { world.appendTranscriptLocked(req.SessionID, ws, item) }
	appendItem(map[string]any{"type": "user", "uuid": req.MessageID, "cwd": ws})
	appendItem(map[string]any{"type": "assistant", "isApiErrorMessage": true})
	appendItem(map[string]any{"type": "assistant", "message": map[string]string{"model": "claude"}})
	if got := d.observeFromTranscript(req); got.State != agentflow.ObserveUnknown {
		t.Fatalf("缺少边界仍判定结束：%+v", got)
	}
	appendItem(map[string]any{"type": "system", "subtype": "turn_duration", "uuid": "end"})
	if got := d.observeFromTranscript(req); got.EndOutcome != agentflow.OutcomeSucceeded {
		t.Fatalf("恢复后未清除中间错误：%+v", got)
	}
}

func TestClaudeResult_OnlyTerminalServiceErrorsAreTransient(t *testing.T) {
	for _, tc := range []struct {
		result    string
		transient bool
	}{
		{`{"subtype":"success","is_error":true,"api_error_status":503}`, true},
		{`{"subtype":"error_during_execution","api_error_status":401}`, false},
		{`{"subtype":"error_during_execution","api_error_status":503,"permission_denials":[{}]}`, false},
		{`{"subtype":"error_max_turns"}`, false},
		{`{"subtype":"success"}`, false},
	} {
		turn := &turnRecord{MessageID: "message"}
		s := &claudeSession{turns: map[string]*turnRecord{"message": turn}, activeMsgID: "message"}
		s.handleAssistant([]byte(`{"error":"server_error"}`))
		if turn.Ended || turn.Transient {
			t.Fatal("中间错误提前结束了轮次")
		}
		s.handleResult([]byte(tc.result))
		if !turn.Ended || turn.Transient != tc.transient {
			t.Fatalf("终态分类错误：%s", tc.result)
		}
	}
}
