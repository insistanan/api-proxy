package agentflow

import (
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestResume_UnsentModelChangeKeepsDecisionAndLastDeliveredModel(t *testing.T) {
	f := newFlowFixture(t)
	run := f.start(t)
	first := f.driver.sends[0]
	run = f.report(t, run, "task-1", FeedbackDecision, "选择哪个方案？")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	cmd := command(run, "resume", "task-1")
	cmd.Input, cmd.Model = "方案一", "provider/manual"
	f.driver.onSend = func(SendRequest) (SendReceipt, error) {
		return SendReceipt{}, &DriverError{Kind: DriverRejected, Reason: "已切模但未入队"}
	}
	run = f.submit(t, run, cmd)
	f.counts(t, 1, 2, 0)
	step := run.Execution.Steps[0]
	if !step.ModelCheck || !step.InFlight || step.Sent == false || step.Model != first.Model || step.RequestedModel != "" || step.MessageID != first.MessageID ||
		step.DecisionID != cmd.DecisionID || step.Input != cmd.Input || !f.driver.sends[1].AllowModelChange {
		t.Fatalf("尚未投递的换模覆盖了已确认记录或回答：%+v", step)
	}
	run = f.observe(t, run, "task-1", ObserveResult{State: ObserveConfig, Model: cmd.Model, ThinkingLevel: first.ThinkingLevel})
	if !run.Execution.Steps[0].RequiresConfig || run.Execution.Steps[0].ModelCheck {
		t.Fatal("配置漂移时应要求明确目标")
	}
	cmd = command(run, "resume", "task-1")
	cmd.Input = "方案二"
	if _, err := f.Control(t.Context(), run.ID, cmd); !errors.Is(err, ErrInvalid) {
		t.Fatalf("自动沿用了未获授权的原生变更：%v", err)
	}
	cmd.Model, cmd.ThinkingLevel = first.Model, first.ThinkingLevel
	f.driver.onSend = nil
	run = f.submit(t, run, cmd)
	f.counts(t, 1, 3, 0)
	answer := f.driver.sends[2]
	if answer.Prompt != cmd.Input || answer.PreviousMessageID != first.MessageID || !answer.AllowModelChange || answer.Model != first.Model ||
		run.Execution.Steps[0].Decision != nil || run.Execution.Steps[0].DecisionID != "" || run.Execution.Steps[0].Input != "" {
		t.Fatalf("回答未正确投递或消费：%+v", answer)
	}
}

func (f *flowFixture) due(t *testing.T, run Run) {
	t.Helper()
	if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_jobs SET wake_at=1,state=json_set(state,'$.steps[0].retryAt',1) WHERE run_id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
}

func TestRetry_RequiresConfirmedEndAndNeverChangesModel(t *testing.T) {
	for _, outcome := range []string{OutcomeSucceeded, OutcomeFailed, OutcomeInterrupted, OutcomeSuperseded} {
		t.Run(outcome, func(t *testing.T) {
			f := newFlowFixture(t)
			f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 1, 10
			run := f.start(t)
			run = f.end(t, run, "task-1", OutcomeInterrupted)
			cmd := command(run, "resume", "task-1")
			cmd.Model, cmd.ThinkingLevel = "provider/manual", "medium"
			run = f.submit(t, run, cmd)
			run = f.end(t, run, "task-1", outcome)
			step := run.Execution.Steps[0]
			if outcome == OutcomeInterrupted || outcome == OutcomeSuperseded {
				if step.Status != "interrupted" || step.RetryAt != 0 {
					t.Fatalf("人工干预后仍预约自动继续：%+v", step)
				}
				return
			}
			if step.Status != "retrying" || step.RetryAt != run.UpdatedAt+10000 {
				t.Fatalf("自动继续期限不符：%+v", step)
			}
			f.due(t, run)
			run = f.advance(t, run.ID)
			f.counts(t, 1, 3, 0)
			manual, retry := f.driver.sends[1], f.driver.sends[2]
			if retry.SessionID != manual.SessionID || retry.PreviousMessageID != manual.MessageID || retry.Model != cmd.Model || retry.ThinkingLevel != cmd.ThinkingLevel ||
				retry.Prompt != "继续" || retry.AllowModelChange || retry.AllowThinkingChange {
				t.Fatalf("自动继续错误地切换模型、档位或会话：%+v", retry)
			}
			run = f.end(t, run, "task-1", OutcomeFailed)
			if run.Status != "interrupted" || run.Execution.Steps[0].Retries != 1 {
				t.Fatal("没有遵守自动继续上限")
			}
		})
	}
}

func TestRetry_ManualAndDueWakeReserveOnce(t *testing.T) {
	f := newFlowFixture(t)
	f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 5, 3600
	run := f.end(t, f.start(t), "task-1", OutcomeSucceeded)
	cmd := command(run, "resume", "task-1")
	f.due(t, run)
	var wg sync.WaitGroup
	var manual, automatic error
	wg.Go(func() { _, manual = f.Control(t.Context(), run.ID, cmd) })
	wg.Go(func() { _, automatic = f.mutateRun(t.Context(), run.ID, nil) })
	wg.Wait()
	if automatic != nil || (manual != nil && !errors.Is(manual, ErrConflict)) {
		t.Fatalf("并发继续异常：%v，%v", manual, automatic)
	}
	f.counts(t, 1, 2, 0)
	if f.driver.sends[1].Prompt != "继续" || f.driver.sends[1].TurnID == cmd.Turn {
		t.Fatal("没有只预留一个新的继续轮次")
	}
}

func TestFeedback_ConflictsAndTerminalReplay(t *testing.T) {
	f := newFlowFixture(t)
	run := f.start(t)
	source, event := feedbackFor(run, "task-1", FeedbackFinish, "已完成")
	wrong := source
	wrong.MessageID = "other"
	if _, err := f.feedback(t.Context(), wrong, event); !errors.Is(err, ErrConflict) {
		t.Fatalf("跨消息反馈未拒绝：%v", err)
	}
	if _, err := f.feedback(t.Context(), source, event); err != nil {
		t.Fatal(err)
	}
	conflict := event
	conflict.EventID, conflict.Kind = rand.Text(), FeedbackFail
	if _, err := f.feedback(t.Context(), source, conflict); !errors.Is(err, ErrConflict) {
		t.Fatalf("同轮接受了两次终结反馈：%v", err)
	}
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	if again, err := f.feedback(t.Context(), source, event); err != nil || again.EventCount != run.EventCount || again.UpdatedAt != run.UpdatedAt {
		t.Fatalf("已结束运行未幂等返回：%v", err)
	}
	event.Text = "改写结果"
	if _, err := f.feedback(t.Context(), source, event); !errors.Is(err, ErrConflict) {
		t.Fatalf("同一事件编号被复用：%v", err)
	}
}

func TestSchedule_NoReleaseOnAbnormalEndOrMissingBoundary(t *testing.T) {
	for _, outcome := range []string{OutcomeFailed, OutcomeInterrupted, OutcomeSuperseded} {
		t.Run(outcome, func(t *testing.T) {
			f := newFlowFixture(t)
			f.addTask("next", "agent-2", "task-1")
			run := f.report(t, f.start(t), "task-1", FeedbackFinish, "保留交付")
			run = f.observe(t, run, "task-1", ObserveResult{State: ObserveEnded, EndOutcome: OutcomeSucceeded})
			if run.Status != "unknown" || !run.Execution.Steps[0].InFlight {
				t.Fatal("没有结束边界就放行了下游")
			}
			run = f.end(t, run, "task-1", outcome)
			if step := run.Execution.Steps[0]; step.Status != "interrupted" || step.Delivery != "保留交付" {
				t.Fatalf("异常结束后未保留交付：%+v", step)
			}
			f.counts(t, 1, 1, 0)
		})
	}
}

func TestSchedule_BusinessFailureWaitsForEndAndOnlyBlocksDependents(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("dependent", "agent-1", "task-1")
	f.addTask("independent", "agent-1")
	f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 2, 10
	run := f.report(t, f.start(t), "task-1", FeedbackFail, "业务失败")
	if !run.Execution.Steps[0].InFlight || run.CompletedAt != 0 {
		t.Fatal("业务失败提前释放了原生会话")
	}
	f.counts(t, 1, 1, 0)
	run = f.end(t, run, "task-1", OutcomeFailed)
	f.counts(t, 1, 2, 0)
	if run.Execution.Steps[0].Status != RunStatusFailed || run.Execution.step("dependent").Status != "blocked" ||
		run.Execution.step("independent").Turn != f.driver.sends[1].TurnID || strings.Contains(f.driver.sends[1].Prompt, "业务失败") {
		t.Fatalf("独立任务被阻断或接收了非依赖交付：%+v", run.Execution)
	}
}
