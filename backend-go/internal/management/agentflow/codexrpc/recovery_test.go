package codexrpc

import (
	"encoding/json"
	"testing"
)

func TestCodexRetry_WaitsForMatchingTerminalNotification(t *testing.T) {
	turn := &turnState{MessageID: "message", TurnID: "turn"}
	thread := &threadState{ActiveMsgID: turn.MessageID, Turns: map[string]*turnState{turn.MessageID: turn}}
	d := &Driver{threads: map[string]*threadState{"thread": thread}}
	d.handleNotification("error", json.RawMessage(`{"threadId":"thread","turnId":"turn","willRetry":true,"error":{"message":"retrying"}}`))
	d.handleNotification("turn/completed", json.RawMessage(`{"threadId":"thread","turn":{"id":"other","status":"failed"}}`))
	if turn.Ended || turn.Transient || turn.Reason != "" {
		t.Fatal("中间错误或其他轮次的通知改变了当前轮次")
	}
	d.handleNotification("turn/completed", json.RawMessage(`{"threadId":"thread","turn":{"id":"turn","status":"failed","error":{"codexErrorInfo":"serverOverloaded"}}}`))
	if !turn.Ended || !turn.Transient || turn.EndIdle == "" {
		t.Fatalf("未识别明确的临时终态：%+v", turn)
	}
}

func TestCodexRetry_UsesStructuredErrorOnly(t *testing.T) {
	for info, want := range map[string]bool{
		`{"httpConnectionFailed":{"httpStatusCode":503}}`:        true,
		`{"responseStreamDisconnected":{"httpStatusCode":null}}`: true,
		`{"httpConnectionFailed":{"httpStatusCode":403}}`:        false,
		`"usageLimitExceeded"`:                                   false,
		`null`:                                                   false,
	} {
		err := &turnError{Message: "serverOverloaded 503", Info: json.RawMessage(info)}
		if err.transient() != want {
			t.Errorf("临时错误分类不符：%s", info)
		}
	}
}
