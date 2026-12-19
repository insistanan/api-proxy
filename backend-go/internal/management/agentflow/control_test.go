package agentflow

import (
	"errors"
	"testing"
)

func TestControl_PauseWaitsForSessionPreparation(t *testing.T) {
	f := newFlowFixture(t)
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_turns SET phase='starting' WHERE id=?`, first.ID); err != nil {
		t.Fatal(err)
	}
	run = f.advanceRun(t, run, "pause", "")
	run = f.advanceRun(t, run, "", "")
	if run.Status != "pausing" {
		t.Fatalf("准备中的会话被提前释放：%s", run.Status)
	}
	if _, err := f.Control(t.Context(), run.ID, Control{Action: "resume", Revision: run.UpdatedAt}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("准备未结束就允许继续：%v", err)
	}
	f.expectCall(t, "")
	f.notify(t, first.ID, "unsent", "", "")
	run = f.advanceRun(t, run, "", "")
	if step := run.Execution.step("task-1"); step.Status != "paused" || step.Sent {
		t.Fatalf("未正确结算撤回结果：%+v", step)
	}
	f.expectCall(t, "")
}

func TestRecovery_WaitsForPreparationBeforeReleasingSession(t *testing.T) {
	for _, action := range []string{"", "pause", "stop"} {
		t.Run("intent="+action, func(t *testing.T) {
			f := newFlowFixture(t)
			run := f.advanceRun(t, f.launch(t), "", "")
			first := f.expectCall(t, "start")
			if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_turns SET phase='starting' WHERE id=?`, first.ID); err != nil {
				t.Fatal(err)
			}
			if action != "" {
				run = f.advanceRun(t, run, action, "")
			}
			f.scheduler.ready.Store(false)
			if err := f.tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := f.expectCall(t, "observe"); got.ID != first.ID {
				t.Fatalf("没有核对准备中的原轮次：%+v", got)
			}
			var phase, intent string
			if err := f.db.QueryRowContext(t.Context(), `SELECT phase,intent FROM flow_turns WHERE id=?`, first.ID).Scan(&phase, &intent); err != nil {
				t.Fatal(err)
			}
			if phase != "starting" || intent != firstValue(action, "hold") {
				t.Fatalf("提前释放会话或丢失控制意图：%s, %s", phase, intent)
			}
			run = f.advanceRun(t, run, "", "")
			if run.Status != "unknown" || run.CompletedAt != 0 {
				t.Fatalf("准备未结束就结算了任务：%+v", run.Execution)
			}
			checked := f.advanceRun(t, run, "check", "task-1")
			if got := f.expectCall(t, "observe"); !got.InspectOnly || checked.UpdatedAt != run.UpdatedAt {
				t.Fatalf("手动核对不应追加等待准备锁的监督者：%+v", got)
			}
			f.notify(t, first.ID, "unsent", "", "")
			run = f.advanceRun(t, run, "", "")
			want := map[string]string{"": "interrupted", "pause": "paused", "stop": RunStatusCancelled}[action]
			if step := run.Execution.step("task-1"); step.Status != want || step.Sent {
				t.Fatalf("交还执行权后未正确结算：%+v", step)
			}
			f.expectCall(t, "")
		})
	}
}

func TestControl_CheckDoesNotDispatchOrConsumePendingDelivery(t *testing.T) {
	f := newFlowFixture(t)
	g := &f.input.Graph
	g.Nodes = append(g.Nodes, FlowNode{ID: "next", Kind: NodeKindTask, Content: "第二步"})
	g.Edges = append(g.Edges, FlowEdge{Source: "agent-1", Target: "next", Kind: EdgeKindBind})
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	f.notify(t, first.ID, "succeeded", EventCompleted, "已交付")
	checked := f.advanceRun(t, run, "check", "task-1")
	observe := f.expectCall(t, "observe")
	if checked.UpdatedAt != run.UpdatedAt || !observe.InspectOnly || observe.ID != first.ID {
		t.Fatalf("核对不应修改运行或派发任务：%+v", observe)
	}
	f.expectCall(t, "")
	if err := f.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.expectCall(t, "resume"); got.Previous != "message-"+first.ID {
		t.Fatalf("正常调度未接续已交付轮次：%+v", got)
	}
	f.expectCall(t, "")
}

func TestControl_CheckReattachesOnlyWithoutPendingControl(t *testing.T) {
	f := newFlowFixture(t)
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	f.notify(t, first.ID, "unknown", "", "")
	run = f.advanceRun(t, run, "", "")
	checked := f.advanceRun(t, run, "check", "task-1")
	if got := f.expectCall(t, "observe"); got.InspectOnly || got.ID != first.ID || checked.UpdatedAt != run.UpdatedAt {
		t.Fatalf("失联后未重新监督原轮次：%+v", got)
	}
	run = f.advanceRun(t, run, "pause", "task-1")
	f.expectCall(t, "interrupt")
	f.notify(t, first.ID, "unknown", "", "")
	run = f.advanceRun(t, run, "", "")
	checked = f.advanceRun(t, run, "check", "task-1")
	if got := f.expectCall(t, "observe"); !got.InspectOnly || got.ID != first.ID || checked.UpdatedAt != run.UpdatedAt {
		t.Fatalf("中断待确认时未限制为单次核对：%+v", got)
	}
	f.expectCall(t, "")
}

func TestControl_UnconfirmedResumePreservesLastDeliveredMessage(t *testing.T) {
	f := newFlowFixture(t)
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	f.notify(t, first.ID, "interrupted", "", "")
	run = f.advanceRun(t, run, "", "")
	run = f.advanceRun(t, run, "resume", "task-1")
	second := f.expectCall(t, "resume")
	if second.ID == first.ID || second.Previous != "message-"+first.ID {
		t.Fatalf("未使用上一条已投递消息续接：%+v", second)
	}
	f.notify(t, second.ID, "sending", "", "")
	run = f.advanceRun(t, run, "pause", "task-1")
	f.expectCall(t, "")
	checkPrevious := func(action string) {
		t.Helper()
		if got := f.expectCall(t, action); got.ID != second.ID || got.Previous != second.Previous || got.Prompt != "" {
			t.Fatalf("%s 混用了待投递输入和上一条已投递消息：%+v", action, got)
		}
	}
	f.advanceRun(t, run, "check", "task-1")
	checkPrevious("observe")
	f.scheduler.ready.Store(false)
	if err := f.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkPrevious("observe")
	f.notify(t, second.ID, "unknown", "", "")
	run = f.advanceRun(t, run, "", "")
	run = f.advanceRun(t, run, "pause", "task-1")
	checkPrevious("interrupt")
	f.notify(t, second.ID, "unsent", "", "")
	run = f.advanceRun(t, run, "", "")
	run = f.advanceRun(t, run, "resume", "")
	f.advanceRun(t, run, "resume", "task-1")
	if got := f.expectCall(t, "resume"); got.Previous != second.Previous || got.SessionID != second.SessionID || got.AllowModelChange {
		t.Fatalf("撤回后错误地从未投递消息继续：%+v", got)
	}
	f.expectCall(t, "")
}

func TestControl_RestartAndRetryObserveBeforeInterrupt(t *testing.T) {
	for _, action := range []string{"pause", "stop"} {
		t.Run(action, func(t *testing.T) {
			f := newFlowFixture(t)
			run := f.advanceRun(t, f.launch(t), "", "")
			first := f.expectCall(t, "start")
			f.notify(t, first.ID, "running", "", "")
			run = f.advanceRun(t, run, action, "")
			attempt := f.expectCall(t, "interrupt")
			if attempt.ID != first.ID || attempt.Revision != run.UpdatedAt {
				t.Fatalf("中断未绑定本次控制：%+v", attempt)
			}
			f.scheduler.ready.Store(false)
			if err := f.tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := f.expectCall(t, "observe"); got.ID != first.ID || got.Prompt != "" {
				t.Fatalf("重启后未只读核对原轮次：%+v", got)
			}
			f.expectCall(t, "")
			f.notify(t, first.ID, "unknown", "", "")
			run = f.advanceRun(t, run, "", "")
			if run.Status != "unknown" || run.Execution.Control != action {
				t.Fatalf("未保留原控制意图：%+v", run.Execution)
			}
			if _, err := f.Control(t.Context(), run.ID, Control{Revision: run.UpdatedAt, Action: "resume"}); !errors.Is(err, ErrInvalid) && !errors.Is(err, ErrConflict) {
				t.Fatalf("未确认中断就恢复了调度：%v", err)
			}
			run = f.advanceRun(t, run, "check", "task-1")
			f.expectCall(t, "observe")
			run = f.advanceRun(t, run, action, "task-1")
			retry := f.expectCall(t, "interrupt")
			if retry.ID != first.ID || retry.Revision <= attempt.Revision || retry.Revision != run.UpdatedAt {
				t.Fatalf("重试没有替换旧控制：%+v", retry)
			}
			run = f.advanceRun(t, run, "", "")
			if run.Status != pendingControl(action) {
				t.Fatalf("旧的待确认覆盖了中断重试：%s", run.Status)
			}
			f.expectCall(t, "")
			f.notify(t, first.ID, "interrupted", "", "")
			run = f.advanceRun(t, run, "", "")
			if action == "stop" && (run.CompletedAt == 0 || run.Status != RunStatusCancelled) {
				t.Fatalf("未结算停止：%+v", run.Execution)
			}
			if action == "pause" {
				if run.Status != "paused" || run.CompletedAt != 0 {
					t.Fatalf("未结算暂停：%+v", run.Execution)
				}
				f.advanceRun(t, run, "resume", "")
				if got := f.expectCall(t, "resume"); got.Model != first.Model || got.AllowModelChange || got.SessionID != "session-a" {
					t.Fatalf("继续未沿用原会话或原模型：%+v", got)
				}
			}
			f.expectCall(t, "")
		})
	}
}
