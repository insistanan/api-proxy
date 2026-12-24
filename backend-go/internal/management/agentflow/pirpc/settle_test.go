package pirpc

import (
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

func TestSettled_RecoveredErrorDoesNotOverrideEnd(t *testing.T) {
	turn := &turnRecord{MessageID: "m"}
	s := &rpcSession{activeMsgID: "m", turns: map[string]*turnRecord{"m": turn}}
	s.handleEvent(rpcEvent{Type: "error", Error: "retrying"})
	if turn.Ended {
		t.Fatal("提前结束")
	}
	s.handleEvent(rpcEvent{Type: "agent_settled"})
	if turn.EndOutcome != agentflow.OutcomeSucceeded || turn.Reason != "" {
		t.Fatalf("原生恢复后仍失败：%+v", turn)
	}
}
