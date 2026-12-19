package agentflow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestJoin_SchedulesOnlyExplicitFollowupsAfterDeliveryAndEnd(t *testing.T) {
	f := newFlowFixture(t)
	ctx := t.Context()
	workspace := t.TempDir()
	const id = "skill-followups"
	payload, err := json.Marshal(map[string]any{
		"client": f.driver.ID(), "script": "test-script", "title": "分析目录", "workspace": workspace,
		"sessionId": "session-a", "messageId": "native-input", "previousIdle": "previous-end", "model": "example/original",
		"prompt":    "@agent-orchestration 先分析目录，做完后，让opencode的example/review模型来为我核对结论，不改文件，然后让 example/report 输出报告。",
		"followups": []nativeFollowup{{"example/review", "核对结论，不改文件"}, {"example/report", "输出报告"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ExecContext(ctx, `INSERT INTO flow_joins(id,payload,expires) VALUES (?,?,?)`,
		id, string(payload), time.Now().Add(time.Minute).UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if err := f.join(ctx, joinRequest{id, string(payload)}); err != nil {
		t.Fatal(err)
	}
	first := f.expectCall(t, "observe")
	detail, err := f.GetRun(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	run := detail.Run
	if len(run.Execution.Steps) != 3 || len(run.Graph.Nodes) != 5 || len(run.Graph.Edges) != 6 || run.Execution.Steps[0].ThinkingLevel != "" {
		t.Fatalf("未保留原生轮次和完整接力图：%+v", run.Execution)
	}
	for _, phase := range []string{"running", "succeeded"} {
		if _, err := f.db.ExecContext(ctx, `UPDATE flow_turns SET phase=?,report='completed',detail='原始结论',dirty=1 WHERE id=?`, phase, first.ID); err != nil {
			t.Fatal(err)
		}
		run = f.advanceRun(t, run, "", "")
		if phase == "running" {
			f.expectCall(t, "")
		}
	}
	second := f.expectCall(t, "resume")
	if second.Previous != "native-input" || second.SessionID != "session-a" || second.Workspace != workspace ||
		second.Model != "example/review" || !second.AllowModelChange || second.Thinking != "high" ||
		!strings.Contains(second.Prompt, "核对结论，不改文件") || !strings.Contains(second.Prompt, "原始结论") {
		t.Fatalf("未按用户指定的第一步接力：%+v", second)
	}
	f.expectCall(t, "")
	f.notify(t, second.ID, "succeeded", EventCompleted, "核对结果")
	f.advanceRun(t, run, "", "")
	third := f.expectCall(t, "resume")
	if third.Previous != "message-"+second.ID || third.Model != "example/report" || !third.AllowModelChange ||
		third.SessionID != "session-a" || !strings.Contains(third.Prompt, "核对结果") || !strings.Contains(third.Prompt, "输出报告") {
		t.Fatalf("接力顺序或交付错误：%+v", third)
	}
	f.expectCall(t, "")
}

func TestNativePlan_RejectsUnconfirmedModelsAndTruncatedInstructions(t *testing.T) {
	f := newFlowFixture(t)
	step := Step{Agent: "agent-1", NodeID: "task-1", Client: f.driver.ID(), Workspace: t.TempDir(), Model: "example/original"}
	for _, prompt := range []string{
		"先分析，完成后让 example/other 编译", "先分析，完成后让 example/chat-pro 编译",
		"先分析，不要让 example/chat 编译", "先分析，完成后让 example/chat 不要编译",
		"先分析，完成后让 example/chat 编译，但不要打包", "先分析，完成后让 example/chat 检查",
		"先分析，完成后让 example/chat 编译，再让 example/other 检查",
	} {
		input := CreateRunInput{Prompt: "@agent-orchestration " + prompt}
		if _, err := nativePlan(&input, step, []nativeFollowup{{"example/chat", "编译"}}); !errors.Is(err, ErrInvalid) || input.Graph != nil {
			t.Fatalf("接受了未授权的接力：%s，%v", prompt, err)
		}
	}
}
