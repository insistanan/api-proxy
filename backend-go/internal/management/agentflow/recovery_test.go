package agentflow

import (
	"crypto/rand"
	"strings"
	"testing"
)

func startRelay(t *testing.T, f *flowFixture, auto bool) Run {
	t.Helper()
	p := relayPlan()
	source := f.native(t, p)
	source.Policy.AutoResume = auto
	r, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "恢复", Plan: p})
	if err != nil {
		t.Fatal(err)
	}
	run := f.report(t, f.advance(t, r.RunID), "design", FeedbackFinish, "实施方案")
	run = f.end(t, run, "design", OutcomeSucceeded)
	f.counts(t, 1, 1, 0)
	return run
}

func registerManaged(t *testing.T, f *flowFixture, sent SendRequest) {
	t.Helper()
	source := LocalSource{Client: sent.Client, Scope: f.driver.Scope(), Workspace: sent.Workspace,
		SessionID: sent.SessionID, MessageID: sent.MessageID, PreviousIdle: sent.PreviousIdle,
		Prompt: sent.Prompt, Model: sent.Model, ThinkingLevel: sent.ThinkingLevel}
	receipt, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "受管任务"})
	if err != nil || receipt.Turn != sent.TurnID {
		t.Fatalf("登记受管轮次失败：%+v，%v", receipt, err)
	}
}

func recoverBuild(t *testing.T, f *flowFixture, run Run, prompt string) Run {
	t.Helper()
	step := run.Execution.step("build")
	if step.Status != "retrying" || step.RetryAt != run.UpdatedAt+30000 {
		t.Fatalf("恢复时间或状态错误：%+v", step)
	}
	if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_jobs SET wake_at=1,state=json_set(state,'$.steps[1].retryAt',1) WHERE run_id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	run = f.advance(t, run.ID)
	f.counts(t, 1, step.Retries+2, 0)
	req := f.driver.sends[step.Retries+1]
	if !req.Automatic || !req.KeepModel || req.SessionID != step.SessionID || req.PreviousMessageID != step.MessageID || !strings.Contains(req.Prompt, prompt) {
		t.Fatalf("未按中断原因在原会话继续：%+v", req)
	}
	return run
}

func TestRecovery_TransientThenMissingDeliverySharesBudget(t *testing.T) {
	f := newFlowFixture(t)
	run := startRelay(t, f, true)
	run = f.observe(t, run, "build", ObserveResult{State: ObserveEnded, Delivered: true, EndIdle: "end-first", EndOutcome: OutcomeFailed, Transient: true})
	run = recoverBuild(t, f, run, "临时服务错误")
	registerManaged(t, f, f.driver.sends[1])
	run = recoverBuild(t, f, f.end(t, run, "build", OutcomeSucceeded), "只补交")
	run = f.observe(t, run, "build", ObserveResult{State: ObserveEnded, Delivered: true, EndIdle: "end-last", EndOutcome: OutcomeFailed, Transient: true})
	if step := run.Execution.step("build"); step.Retries != 2 || step.Status != "interrupted" {
		t.Fatalf("超出恢复预算：%+v", step)
	}
}

func TestRecovery_MissingDeliveryRemindsOnce(t *testing.T) {
	f := newFlowFixture(t)
	run := startRelay(t, f, true)
	registerManaged(t, f, f.driver.sends[0])
	run = recoverBuild(t, f, f.end(t, run, "build", OutcomeSucceeded), "只补交")
	registerManaged(t, f, f.driver.sends[1])
	run = f.end(t, run, "build", OutcomeSucceeded)
	if step := run.Execution.step("build"); step.Status != "interrupted" || step.Retries != 1 {
		t.Fatalf("重复提醒：%+v", step)
	}
}

func TestRecovery_DoesNotRetryWithoutEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, outcome   string
		auto, transient bool
	}{
		{"未授权", OutcomeFailed, false, true},
		{"无临时错误分类", OutcomeFailed, true, false},
		{"未登记", OutcomeSucceeded, true, false},
		{"人工中断", OutcomeInterrupted, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFlowFixture(t)
			run := startRelay(t, f, tc.auto)
			run = f.observe(t, run, "build", ObserveResult{State: ObserveEnded, Delivered: true, EndIdle: "end", EndOutcome: tc.outcome, Transient: tc.transient})
			if step := run.Execution.step("build"); step.Status != "interrupted" || step.RetryAt != 0 {
				t.Fatalf("不应自动继续：%+v", step)
			}
		})
	}
}
