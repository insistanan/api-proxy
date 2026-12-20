package agentflow

import (
	"crypto/rand"
	"strings"
	"testing"
)

func TestConnect_RelayUsesTargetBoundaryAndDirectDelivery(t *testing.T) {
	f := newFlowFixture(t)
	p := relayPlan()
	source := f.native(t, p)
	receipt, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "接力", Plan: p})
	if err != nil {
		t.Fatal(err)
	}
	run := f.advance(t, receipt.RunID)
	f.counts(t, 0, 0, 0)
	if len(run.Execution.Sessions) != 3 || len(run.Execution.Steps) != 5 || run.Graph != nil || len(f.driver.observes) != 1 {
		t.Fatalf("原生首项没有按计划仅登记并观察：%+v", run.Execution)
	}
	first := f.driver.observes[0]
	if first.MessageID != source.MessageID || first.PreviousIdle != source.PreviousIdle || first.TurnID != receipt.Turn || !first.Delivered {
		t.Fatalf("原生输入或边界变化：%+v", first)
	}
	finish := func(node, text string) {
		t.Helper()
		run = f.report(t, run, node, FeedbackFinish, text)
		run = f.end(t, run, node, OutcomeSucceeded)
	}
	finish("design", "原始方案")
	f.counts(t, 1, 1, 0)
	build := f.driver.sends[0]
	if build.SessionID == source.SessionID || build.PreviousMessageID != "" || build.PreviousIdle != "" || build.Model != "provider/second" ||
		build.Workspace != source.Workspace || !strings.Contains(build.Prompt, "原始方案") || strings.Contains(build.Prompt, "验收") {
		t.Fatalf("B 不是独立会话或收到错误资料：%+v", build)
	}
	finish("build", "实施结果")
	f.counts(t, 2, 2, 0)
	check := f.driver.sends[1]
	if check.SessionID == source.SessionID || check.SessionID == build.SessionID || check.PreviousMessageID != "" || check.PreviousIdle != "" ||
		check.ThinkingLevel != "low" || !strings.Contains(check.Prompt, "实施结果") || strings.Contains(check.Prompt, "原始方案") {
		t.Fatalf("C 未独立创建或收到了间接交付：%+v", check)
	}
	finish("check", "检查结果")
	f.counts(t, 2, 3, 0)
	fix := f.driver.sends[2]
	if fix.SessionID != build.SessionID || fix.PreviousMessageID != build.MessageID || fix.PreviousIdle != "end-"+build.TurnID ||
		fix.AllowModelChange || !fix.AllowThinkingChange || fix.ThinkingLevel != "medium" || !strings.Contains(fix.Prompt, "检查结果") ||
		strings.Contains(fix.Prompt, "实施结果") || !strings.Contains(fix.Prompt, "修正，不提交") {
		t.Fatalf("返回 B 必须用 B 的边界和 C 的交付：%+v", fix)
	}
	finish("fix", "修正结果")
	f.counts(t, 2, 4, 0)
	review := f.driver.sends[3]
	if review.SessionID != source.SessionID || review.PreviousMessageID != source.MessageID || review.PreviousIdle != "end-"+receipt.Turn ||
		!review.AllowModelChange || review.Model != "provider/manual" || !strings.Contains(review.Prompt, "修正结果") || strings.Contains(review.Prompt, "检查结果") {
		t.Fatalf("回到 A 未按授权续接：%+v", review)
	}
	finish("review", "验收结果")
	f.counts(t, 2, 4, 0)
	runs, err := f.ListRuns(t.Context(), 100)
	if err != nil || len(runs) != 1 || runs[0].ID != receipt.RunID || run.Status != RunStatusCompleted || run.CompletedAt == 0 {
		t.Fatalf("接力未在同一条运行完成：%+v，%v", runs, err)
	}
	var sessions, tasks, turns int
	err = f.db.QueryRowContext(t.Context(), `SELECT count(DISTINCT native_session),count(DISTINCT node_id),count(*) FROM flow_turns WHERE run_id=?`, run.ID).
		Scan(&sessions, &tasks, &turns)
	if err != nil || sessions != 3 || tasks != 5 || turns != 5 {
		t.Fatalf("实际会话/任务/轮次 %d/%d/%d：%v", sessions, tasks, turns, err)
	}
}
