package codexrpc

import (
	"encoding/json"
	"testing"

	"insistanan/api-proxy/internal/management/agentflow"
)

func TestNativeOrigin_ExplicitActiveTurnOnly(t *testing.T) {
	var thread nativeThread
	if err := json.Unmarshal([]byte(`{"id":"thread","turns":[{"id":"a","status":"completed"},{"id":"b","status":"inProgress","items":[{"type":"userMessage","content":[{"type":"text","text":"$agent-orchestration 交给 DSH 检查"}]}]}]}`), &thread); err != nil {
		t.Fatal(err)
	}
	thread.CWD = t.TempDir()
	source, err := thread.source("instance")
	if err != nil || !source.SelectedSkill || source.Client != "codex" || source.MessageID != originPrefix+"b" || source.PreviousIdle != "codex-idle-a" {
		t.Fatalf("来源识别失败：%+v %v", source, err)
	}
	turn := &thread.Turns[1]
	turn.Items[0].Content[0].Text = "讨论 $agent-orchestration"
	if _, err := thread.source("instance"); err == nil {
		t.Fatal("误认普通消息为主动接力")
	}
	turn.Items[0].Content[0].Text = source.Prompt
	turn.Items[0].ClientID = "msg_apxf_managed"
	if _, err := thread.source("instance"); err == nil {
		t.Fatal("受管轮次不能再次发起接力")
	}
	turn.Items[0].ClientID = ""
	turn.Status = "completed"
	if _, err := thread.source("instance"); err == nil {
		t.Fatal("已结束的历史输入不能再次发起接力")
	}
	thread.Turns = append(thread.Turns, nativeTurn{ID: "c", Status: "inProgress"})
	got := thread.observeOrigin(source.MessageID)
	if got.State != agentflow.ObserveEnded || got.EndIdle != "codex-idle-b" || got.EndOutcome != agentflow.OutcomeSucceeded {
		t.Fatalf("错误的结束边界：%+v", got)
	}
	thread.Turns = append(thread.Turns, thread.Turns[1])
	if thread.observeOrigin(source.MessageID).State != agentflow.ObserveUnknown {
		t.Fatal("重复轮次不应产生结束证据")
	}
}
