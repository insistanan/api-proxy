package agentflow

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// 两个模拟客户端故意返回同一会话编号，并共享工作区。只用于检查调度器的归属规则。
func crossClientFixture(t *testing.T) (*flowFixture, *recordingDriver) {
	t.Helper()
	f := newFlowFixture(t)
	other := &recordingDriver{client: "other-client", scope: f.driver.Scope()}
	for _, d := range []*recordingDriver{f.driver, other} {
		d.onCreate = func(r CreateSessionRequest) (SessionIdentity, error) {
			return SessionIdentity{SessionID: "ses_same", Model: r.Model, ThinkingLevel: r.ThinkingLevel}, nil
		}
	}
	f.resolve = func(_ context.Context, id string) (AgentDriver, error) {
		switch id {
		case f.driver.ID():
			return f.driver, nil
		case other.ID():
			return other, nil
		default:
			return nil, ErrNotFound
		}
	}
	f.agents = append(f.agents, InstalledAgent{ID: other.ID(), Installed: true, Managed: true, DefaultModel: "other/reviewer",
		Models: []AgentModelOption{{ID: "other/reviewer", ThinkingLevels: []string{"high"}}}})
	g := &f.input.Graph
	g.Nodes = append(g.Nodes, FlowNode{ID: "other", Kind: NodeKindAgent, AgentID: other.ID(), ThinkingLevel: "high"})
	g.Edges = append(g.Edges, FlowEdge{Source: "workspace-1", Target: "other", Kind: EdgeKindBind})
	return f, other
}

func finishOther(t *testing.T, f *flowFixture, other *recordingDriver, run Run, node, delivery string) Run {
	t.Helper()
	run = f.report(t, run, node, FeedbackFinish, delivery)
	turn := run.Execution.step(node).Turn
	if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_turns SET observe_at=1 WHERE id=?`, turn); err != nil {
		t.Fatal(err)
	}
	other.onObserve = func(r ObserveRequest) (ObserveResult, error) {
		if r.TurnID != turn || r.Client != other.ID() {
			return ObserveResult{}, errors.New("观察轮次归属不一致")
		}
		return ObserveResult{Delivered: true, State: ObserveEnded, EndOutcome: OutcomeSucceeded, EndIdle: "other-end-" + turn}, nil
	}
	run = f.advance(t, run.ID)
	other.onObserve = nil
	return run
}

func TestCrossClientParallelAndDirectDelivery(t *testing.T) {
	f, other := crossClientFixture(t)
	f.addTask("parallel", "other")
	f.addTask("review", "other", "task-1")
	f.addTask("return", "agent-1", "review")
	run := f.start(t)
	f.counts(t, 1, 1, 0)
	if len(other.creates) != 1 || len(other.sends) != 1 || !run.Execution.step("parallel").Sent || !run.Execution.step("task-1").Sent {
		t.Fatal("同名原生会话阻塞跨客户端并行")
	}
	a, b := f.driver.sends[0], other.sends[0]
	if a.SessionID != b.SessionID || a.Workspace != b.Workspace || a.MessageID == b.MessageID || a.TurnID == b.TurnID {
		t.Fatal("并行样本未独立预留目标输入")
	}
	wrong, feedback := feedbackFor(run, "task-1", FeedbackFinish, "错误来源")
	wrong.Client = other.ID()
	if _, err := f.feedback(t.Context(), wrong, feedback); !errors.Is(err, ErrConflict) {
		t.Fatalf("另一个客户端可代交反馈，%v", err)
	}
	run = finishOther(t, f, other, run, "parallel", "独立分支交付")
	run = f.report(t, run, "task-1", FeedbackFinish, "首项专属交付")
	if len(other.sends) != 1 {
		t.Fatal("原生首项结束确认前下游已发送")
	}
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	if len(other.sends) != 2 || len(other.creates) != 1 {
		t.Fatal("第二客户端未复用原会话")
	}
	review := other.sends[1]
	if review.PreviousMessageID != b.MessageID || review.PreviousIdle != "other-end-"+b.TurnID || review.Model != b.Model ||
		!strings.Contains(review.Prompt, "首项专属交付") || strings.Contains(review.Prompt, "独立分支交付") {
		t.Fatalf("跨客户端传递了错误边界或非依赖内容，%+v", review)
	}
	run = finishOther(t, f, other, run, "review", "复核专属交付")
	f.counts(t, 1, 2, 0)
	back := f.driver.sends[1]
	if back.PreviousMessageID != a.MessageID || back.PreviousIdle != "end-"+a.TurnID || back.Model != a.Model ||
		!strings.Contains(back.Prompt, "复核专属交付") || strings.Contains(back.Prompt, "首项专属交付") || strings.Contains(back.Prompt, "独立分支交付") {
		t.Fatalf("回原客户端时混入其他会话的边界或间接交付，%+v", back)
	}
	run = f.report(t, run, "return", FeedbackFinish, "最终交付")
	run = f.end(t, run, "return", OutcomeSucceeded)
	if run.Status != RunStatusCompleted || run.DoneCount != 4 || len(other.interrupts) != 0 {
		t.Fatal("跨端运行没有按四个独立任务完成")
	}
}

func TestCrossClientFailureDoesNotReroute(t *testing.T) {
	f, other := crossClientFixture(t)
	f.addTask("review", "other", "task-1")
	other.onSend = func(SendRequest) (SendReceipt, error) {
		return SendReceipt{}, &DriverError{Kind: DriverUnknown, Reason: "模拟第二客户端回执断线"}
	}
	other.onObserve = func(ObserveRequest) (ObserveResult, error) {
		return ObserveResult{State: ObserveUnknown}, nil
	}
	run := f.start(t)
	run = f.report(t, run, "task-1", FeedbackFinish, "等待复核")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	run = f.advance(t, run.ID)
	f.counts(t, 1, 1, 0)
	step := run.Execution.step("review")
	if len(other.creates) != 1 || len(other.sends) != 1 || step.Phase != TurnUnknown || step.Sent ||
		step.Client != other.ID() || step.Model != "other/reviewer" || step.ThinkingLevel != "high" {
		t.Fatalf("第二客户端结果未知时发生重发、换模或改派，%+v", step)
	}
}
