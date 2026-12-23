package agentflow

import (
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestAppend_InsertsPrerequisiteWithoutRestartingRun(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("accept", "agent-1", "task-1")
	run := f.start(t)
	first := f.driver.sends[0]
	input := AppendInput{ID: rand.Text(), PlanRevision: run.Execution.PlanRevision,
		Tasks:        []TaskSpec{{ID: "extra", Session: run.Execution.Steps[0].SessionKey, Input: "补充整改", Needs: []string{"task-1"}}},
		Dependencies: []TaskDependency{{Task: "accept", Needs: []string{"extra"}}}}
	stream, cancel := f.SubscribeRun(run.ID)
	defer cancel()
	receipt, err := f.Append(t.Context(), run.ID, input, f.agents)
	if err != nil {
		t.Fatal(err)
	}
	run = f.read(t, run.ID)
	if run.TaskCount != 3 || run.Execution.PlanRevision != 2 || run.Execution.step("task-1").Turn != first.TurnID ||
		run.Execution.Steps[1].NodeID != "extra" || run.Execution.Steps[2].NodeID != "accept" {
		t.Fatalf("追加重启了在途任务或没有重建依赖顺序：%+v", run.Execution)
	}
	msg := <-stream
	if msg.Plan == nil || msg.PlanRevision != 2 || msg.TaskCount != 3 || len(msg.Steps) != 3 || len(msg.Sessions) != 1 {
		t.Fatalf("结构变更没有在同一修订发布完整计划：%+v", msg)
	}
	if again, err := f.Append(t.Context(), run.ID, input, f.agents); err != nil || again != receipt {
		t.Fatalf("重复追加不幂等：%+v，%v", again, err)
	}
	f.counts(t, 1, 1, 0)
	run = f.report(t, run, "task-1", FeedbackFinish, "初次整改")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	f.counts(t, 1, 2, 0)
	if f.driver.sends[1].SessionID != first.SessionID || !strings.Contains(f.driver.sends[1].Prompt, "补充整改") {
		t.Fatal("追加任务没有复用会话或顺序错误")
	}
	run = f.report(t, run, "extra", FeedbackFinish, "补充交付")
	run = f.end(t, run, "extra", OutcomeSucceeded)
	f.counts(t, 1, 3, 0)
	if !strings.Contains(f.driver.sends[2].Prompt, "补充交付") || !slices.Contains(run.Execution.step("accept").Needs, "extra") {
		t.Fatal("原验收没有等待新增依赖并接收交付")
	}
}

func TestAppend_RejectsInvalidChangesAtomically(t *testing.T) {
	for _, mode := range []string{"循环", "重复任务", "在途依赖", "旧修订", "新会话模型无效"} {
		t.Run(mode, func(t *testing.T) {
			f := newFlowFixture(t)
			f.addTask("accept", "agent-1", "task-1")
			run := f.start(t)
			input := AppendInput{ID: rand.Text(), PlanRevision: 1,
				Tasks: []TaskSpec{{ID: "extra", Session: run.Execution.Steps[0].SessionKey, Input: "新增", Needs: []string{"accept"}}}}
			switch mode {
			case "循环":
				input.Dependencies = []TaskDependency{{Task: "accept", Needs: []string{"extra"}}}
			case "重复任务":
				input.Tasks[0].ID = "task-1"
			case "在途依赖":
				input.Dependencies = []TaskDependency{{Task: "task-1", Needs: []string{"extra"}}}
			case "旧修订":
				input.PlanRevision = 99
			case "新会话模型无效":
				input.Sessions = []SessionSpec{{ID: "new", Client: f.driver.ID(), Workspace: run.Workspace, Model: "unknown"}}
				input.Tasks[0].Session = "new"
			}
			if _, err := f.Append(t.Context(), run.ID, input, f.agents); err == nil {
				t.Fatal("无效追加未拒绝")
			}
			after := f.read(t, run.ID)
			if after.TaskCount != 2 || after.Execution.PlanRevision != 1 || after.Revision != run.Revision {
				t.Fatal("失败追加留下了部分修改")
			}
			f.counts(t, 1, 1, 0)
		})
	}
}

func TestAppend_NewSessionKeepsPauseAndIdempotentReceipt(t *testing.T) {
	f := newFlowFixture(t)
	run := f.controlRun(t, f.start(t), "pause", "")
	input := AppendInput{ID: rand.Text(), PlanRevision: 1,
		Sessions: []SessionSpec{{ID: "extra-session", Client: f.driver.ID(), Workspace: run.Workspace,
			Model: "provider/second", ThinkingLevel: "medium"}},
		Tasks: []TaskSpec{{ID: "extra", Session: "extra-session", Input: "独立补充任务"}}}
	if _, err := f.Append(t.Context(), run.ID, input, f.agents); err != nil {
		t.Fatal(err)
	}
	run = f.read(t, run.ID)
	if run.Execution.Control != "pause" || run.Execution.step("extra").Turn != "" || run.Execution.step("extra").ThinkingLevel != "medium" ||
		run.Execution.session("extra-session").Scope != f.driver.Scope() {
		t.Fatal("追加任务解除暂停或丢失客户端实例")
	}
	f.counts(t, 1, 1, 1)
	changed := input
	changed.Tasks = []TaskSpec{{ID: "extra", Session: "extra-session", Input: "改写请求"}}
	if _, err := f.Append(t.Context(), run.ID, changed, f.agents); !errors.Is(err, ErrConflict) {
		t.Fatalf("相同编号接受了不同追加内容：%v", err)
	}
}

func TestNativeAppend_ContextAndLookupRemainBoundToOriginalRun(t *testing.T) {
	f := newFlowFixture(t)
	source := f.native(t, nil)
	receipt, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "原生任务"})
	if err != nil {
		t.Fatal(err)
	}
	contextReq := streamJSON(t, localEnvelope{Version: LocalProtocol, Action: "context", Body: streamJSON(t, map[string]string{})})
	view, err := f.HandleLocal(t.Context(), source, contextReq)
	if err != nil || view.RunID != receipt.RunID || view.Context == nil || view.Context.PlanRevision != 1 || view.Context.CurrentTask != "task-1" {
		t.Fatalf("没有返回当前运行的结构：%+v，%v", view, err)
	}
	body := nativeAppend{ID: rand.Text(), RunID: receipt.RunID, PlanRevision: 1,
		Tasks: []nativeTask{{ID: "extra", Session: "origin", Input: "追加一项复核", Needs: []string{"task-1"}}}}
	req := localEnvelope{Version: LocalProtocol, Action: "append", Body: streamJSON(t, body)}
	appended, err := f.HandleLocal(t.Context(), source, streamJSON(t, req))
	if err != nil || appended.Status != "appended" || appended.RunID != receipt.RunID {
		t.Fatalf("追加另建了运行或没有确认：%+v，%v", appended, err)
	}
	run := f.read(t, receipt.RunID)
	run = f.report(t, run, "task-1", FeedbackFinish, "首项完成")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	run = f.report(t, run, "extra", FeedbackFinish, "复核完成")
	run = f.end(t, run, "extra", OutcomeSucceeded)
	if run.CompletedAt == 0 {
		t.Fatal("样本未结束")
	}
	req.Lookup = true
	if got, err := f.LookupAppend(t.Context(), source.Client, source.SessionID, source.Workspace, streamJSON(t, req)); err != nil || got != appended {
		t.Fatalf("原生输入结束后无法只读查询原追加：%+v，%v", got, err)
	}
	if _, err := f.LookupAppend(t.Context(), source.Client, source.SessionID, t.TempDir(), streamJSON(t, req)); !errors.Is(err, ErrConflict) {
		t.Fatalf("其他工作区查询到了回执：%v", err)
	}
	f.counts(t, 0, 1, 0)
}

func TestNativeContinuation_ReusesTaskAcrossManualModelSwitch(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("accept", "agent-2", "task-1")
	run := f.start(t)
	run = f.report(t, run, "task-1", FeedbackDecision, "是否继续？")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	oldSource, oldFeedback := feedbackFor(run, "task-1", FeedbackFinish, "迟到交付")
	source := LocalSource{Client: f.driver.ID(), Scope: f.driver.Scope(), SessionID: run.Execution.Steps[0].SessionID,
		MessageID: "msg_manual", Workspace: run.Workspace, PreviousIdle: run.Execution.Sessions[0].EndIdle,
		Prompt: "允许当前模型继续", Model: "provider/manual", ThinkingLevel: "medium"}
	req := connectRequest{ID: rand.Text(), Title: "继续整改"}
	receipt, err := f.connect(t.Context(), source, req)
	if err != nil || receipt.RunID != run.ID {
		t.Fatalf("人工回答没有接回原运行：%+v，%v", receipt, err)
	}
	run = f.read(t, run.ID)
	step := run.Execution.step("task-1")
	if step.Decision != nil || step.DecisionID != "" || step.MessageID != source.MessageID || step.Model != source.Model || step.Turn != receipt.Turn {
		t.Fatalf("原任务未接续或决策未消费：%+v", step)
	}
	if _, err := f.feedback(t.Context(), oldSource, oldFeedback); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧轮次交付覆盖了新轮次：%v", err)
	}
	f.counts(t, 1, 1, 0)
	run = f.report(t, run, "task-1", FeedbackFinish, "新模型完成整改")
	run = f.observe(t, run, "task-1", ObserveResult{State: ObserveEnded, Delivered: true,
		EndIdle: "msg_manual_end", EndOutcome: OutcomeSucceeded, Model: "provider/second", ThinkingLevel: "low"})
	f.counts(t, 2, 2, 0)
	if run.Execution.step("task-1").Status != RunStatusCompleted {
		t.Fatal("执行中换模阻断了已确认交付")
	}
}
