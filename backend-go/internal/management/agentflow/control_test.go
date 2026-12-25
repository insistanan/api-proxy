package agentflow

import (
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestControl_PauseWaitsForSessionPreparation(t *testing.T) {
	f := newFlowFixture(t)
	var pauseErr error
	var pending Run
	f.driver.onCreate = func(r CreateSessionRequest) (SessionIdentity, error) {
		detail, err := f.GetRun(t.Context(), r.RunID)
		if err != nil {
			pauseErr = err
			return SessionIdentity{}, err
		}
		_, pauseErr = f.Control(t.Context(), r.RunID, command(detail.Run, "pause", ""))
		detail, err = f.GetRun(t.Context(), r.RunID)
		if err != nil {
			pauseErr = err
			return SessionIdentity{}, err
		}
		pending = detail.Run
		return SessionIdentity{SessionID: "ses_created", Model: FirstNonEmpty(r.Model, "provider/first"), ThinkingLevel: r.ThinkingLevel}, nil
	}
	run := f.start(t)
	f.counts(t, 1, 0, 0)
	if pauseErr != nil || pending.Status != "pausing" || slices.Contains(pending.Execution.Actions, "resume") || run.Status != "paused" {
		t.Fatalf("创建未交还执行权就完成暂停：%v，%+v，%+v", pauseErr, pending, run)
	}
	run = f.controlRun(t, run, "resume", "")
	f.counts(t, 1, 1, 0)
	if req := f.driver.sends[0]; req.SessionID != "ses_created" || !strings.Contains(req.Prompt, "第一步") || !run.Execution.Steps[0].Sent {
		t.Fatalf("恢复派发时重复创建或改发了继续：%+v", req)
	}
}

func TestControl_RecalledFirstMessageRestoresTaskAndImages(t *testing.T) {
	f := newFlowFixture(t)
	id, err := f.PutImage(testImage(t))
	if err != nil {
		t.Fatal(err)
	}
	f.input.Graph.Nodes[2].Images = []string{id}
	f.driver.onObserve = func(ObserveRequest) (ObserveResult, error) { return ObserveResult{State: ObserveQueued}, nil }
	f.driver.onStop = func(InterruptRequest) (InterruptResult, error) {
		return InterruptResult{Status: InterruptRecalled}, nil
	}
	run := f.start(t)
	if run.Execution.Steps[0].Sent {
		t.Fatal("入队回执被当成投递")
	}
	run = f.controlRun(t, run, "pause", "task-1")
	f.counts(t, 1, 1, 1)
	if run.Execution.Steps[0].Status != "paused" || f.driver.interrupts[0].MessageID != f.driver.sends[0].MessageID {
		t.Fatalf("撤回了其他消息或未完成暂停：%+v", run.Execution)
	}
	f.driver.onObserve = nil
	f.controlRun(t, run, "resume", "task-1")
	f.counts(t, 1, 2, 1)
	first, retry := f.driver.sends[0], f.driver.sends[1]
	if first.MessageID == retry.MessageID || first.SessionID != retry.SessionID || first.Prompt != retry.Prompt || retry.PreviousMessageID != "" ||
		!slices.Equal(retry.Images, []string{id}) {
		t.Fatalf("首次撤回后未恢复原任务和附件：%+v", retry)
	}
}

func TestControl_CheckOnlyObservesAndNeverDispatches(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("next", "agent-1")
	run := f.report(t, f.start(t), "task-1", FeedbackFinish, "第一步交付")
	f.driver.onObserve = func(r ObserveRequest) (ObserveResult, error) {
		return ObserveResult{State: ObserveEnded, Delivered: true, EndIdle: "end-first", EndOutcome: OutcomeSucceeded}, nil
	}
	run = f.controlRun(t, run, "check", "task-1")
	f.counts(t, 1, 1, 0)
	if got := f.driver.observes[len(f.driver.observes)-1]; !got.InspectOnly || got.MessageID != f.driver.sends[0].MessageID {
		t.Fatalf("核对未绑定目标：%+v", got)
	}
	f.driver.onObserve = nil
	f.advance(t, run.ID)
	f.counts(t, 1, 2, 0)
	if strings.Contains(f.driver.sends[1].Prompt, "第一步交付") {
		t.Fatal("串行队列被当作显式交付依赖")
	}
}

func TestControl_ProgressDoesNotInvalidateOtherDecision(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("C", "agent-C")
	run := f.start(t)
	f.counts(t, 2, 2, 0)
	run = f.report(t, run, "C", FeedbackDecision, "选哪一项？")
	run = f.end(t, run, "C", OutcomeSucceeded)
	answer := command(run, "resume", "C")
	if _, err := f.Control(t.Context(), run.ID, answer); !errors.Is(err, ErrInvalid) {
		t.Fatalf("空回答被接受：%v", err)
	}
	answer.Input = "选 A"
	stale := answer
	stale.DecisionID = "old-decision"
	if _, err := f.Control(t.Context(), run.ID, stale); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧决策被接受：%v", err)
	}
	next := f.report(t, run, "task-1", FeedbackProgress, "A 有进展")
	if run.UpdatedAt == next.UpdatedAt || run.Execution.ControlRevision != next.Execution.ControlRevision ||
		run.Execution.step("task-1").ControlRevision != next.Execution.step("task-1").ControlRevision {
		t.Fatal("普通进展不应改变控制资格")
	}
	receipt, err := f.Control(t.Context(), run.ID, answer)
	if err != nil {
		t.Fatal(err)
	}
	f.counts(t, 2, 3, 0)
	if got := f.driver.sends[2]; got.Prompt != answer.Input || got.SessionID != run.Execution.step("C").SessionID {
		t.Fatalf("回答被投递给其他会话：%+v", got)
	}
	if replay, err := f.Control(t.Context(), run.ID, answer); err != nil || replay != receipt {
		t.Fatalf("同一命令没有取回原回执：%+v，%v", replay, err)
	}
	answer.Input = "改为 B"
	if _, err := f.Control(t.Context(), run.ID, answer); !errors.Is(err, ErrConflict) {
		t.Fatalf("命令编号复用未被拒绝：%v", err)
	}
	answer.CommandID = rand.Text()
	if _, err := f.Control(t.Context(), run.ID, answer); !errors.Is(err, ErrConflict) {
		t.Fatalf("换轮后仍接受旧回答：%v", err)
	}
	f.counts(t, 2, 3, 0)
}

func TestControl_GroupPausePreservesIndividualPause(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("later", "agent-1")
	run := f.start(t)
	run = f.controlRun(t, run, "pause", "task-1")
	if run.Status != "pausing" || !run.Execution.Steps[0].InFlight {
		t.Fatal("中断受理被当成停止确认")
	}
	run = f.end(t, run, "task-1", OutcomeInterrupted)
	old := command(run, "resume", "task-1")
	run = f.controlRun(t, run, "pause", "")
	run = f.controlRun(t, run, "resume", "")
	if run.Execution.Steps[0].Status != "paused" || run.Execution.step("later").Status != "pending" {
		t.Fatalf("组恢复越过单独暂停的任务：%+v", run.Execution)
	}
	if _, err := f.Control(t.Context(), run.ID, old); !errors.Is(err, ErrConflict) {
		t.Fatalf("整体修订变化后仍接受旧命令：%v", err)
	}
	f.counts(t, 1, 1, 1)
	f.controlRun(t, run, "resume", "task-1")
	f.counts(t, 1, 2, 1)
	if got := f.driver.sends[1]; got.Prompt != "继续" || got.PreviousMessageID != f.driver.sends[0].MessageID || !got.KeepModel {
		t.Fatalf("单独继续未续接原会话：%+v", got)
	}
}

func TestControl_LateRecallCannotUndoDelivery(t *testing.T) {
	f := newFlowFixture(t)
	f.driver.onStop = func(InterruptRequest) (InterruptResult, error) {
		return InterruptResult{Status: InterruptRecalled}, nil
	}
	run := f.controlRun(t, f.start(t), "stop", "task-1")
	step := run.Execution.Steps[0]
	if run.CompletedAt != 0 || !step.Sent || !step.InFlight || step.MessageID != f.driver.sends[0].MessageID {
		t.Fatalf("迟到撤回覆盖投递事实：%+v", step)
	}
	run = f.end(t, run, "task-1", OutcomeInterrupted)
	if run.Status != RunStatusCancelled || run.CompletedAt == 0 {
		t.Fatalf("原生结束后没有结算停止：%+v", run)
	}
	f.counts(t, 1, 1, 1)
}

func TestRecovery_ObserveOnlyNoInterruptOrExpiredRetry(t *testing.T) {
	for _, action := range []string{"pause", "stop", "retry", "running"} {
		t.Run(action, func(t *testing.T) {
			f := newFlowFixture(t)
			f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 2, 10
			run := f.start(t)
			wantControl, interrupts := "hold", 0
			switch action {
			case "pause", "stop":
				run = f.controlRun(t, run, action, "")
				wantControl, interrupts = action, 1
			case "retry":
				run = f.end(t, run, "task-1", OutcomeFailed)
				f.due(t, run)
			}
			before := len(f.driver.observes)
			f.scheduler.ready.Store(false)
			if err := f.tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			run = f.read(t, run.ID)
			if run.Execution.Control != wantControl || run.Execution.Steps[0].RetryAt != 0 {
				t.Fatalf("重启丢失控制意图或保留过期重试：%+v", run.Execution)
			}
			if action != "retry" {
				if len(f.driver.observes) != before+1 || f.driver.observes[before].MessageID != f.driver.sends[0].MessageID {
					t.Fatal("重启未只核对原消息")
				}
				run = f.end(t, run, "task-1", OutcomeFailed)
			}
			if action != "stop" {
				f.controlRun(t, run, "resume", "")
			} else if run.Status != RunStatusCancelled {
				t.Fatal("停止意图未结算")
			}
			f.counts(t, 1, 1, interrupts)
		})
	}
}
