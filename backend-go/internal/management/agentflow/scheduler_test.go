package agentflow

import (
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// 模拟原生客户端。只有回执来自测试，业务状态始终经过实际调度器和临时 SQLite 库。
type recordingDriver struct {
	mu         sync.Mutex
	client     string
	scope      string
	creates    []CreateSessionRequest
	sends      []SendRequest
	observes   []ObserveRequest
	interrupts []InterruptRequest
	onCreate   func(CreateSessionRequest) (SessionIdentity, error)
	onSend     func(SendRequest) (SendReceipt, error)
	onObserve  func(ObserveRequest) (ObserveResult, error)
	onStop     func(InterruptRequest) (InterruptResult, error)
}

func (d *recordingDriver) ID() string    { return d.client }
func (d *recordingDriver) Scope() string { return d.scope }

func (d *recordingDriver) Create(_ context.Context, r CreateSessionRequest) (SessionIdentity, error) {
	d.mu.Lock()
	d.creates = append(d.creates, r)
	d.mu.Unlock()
	if d.onCreate != nil {
		return d.onCreate(r)
	}
	return SessionIdentity{SessionID: "ses_" + r.TurnID, Model: FirstNonEmpty(r.Model, "provider/first"), ThinkingLevel: r.ThinkingLevel}, nil
}

func (d *recordingDriver) Send(_ context.Context, r SendRequest) (SendReceipt, error) {
	d.mu.Lock()
	d.sends = append(d.sends, r)
	d.mu.Unlock()
	if d.onSend != nil {
		return d.onSend(r)
	}
	return SendReceipt{MessageID: r.MessageID, Queued: true, Model: r.Model, ThinkingLevel: r.ThinkingLevel}, nil
}

func (d *recordingDriver) Observe(_ context.Context, r ObserveRequest) (ObserveResult, error) {
	d.mu.Lock()
	d.observes = append(d.observes, r)
	d.mu.Unlock()
	if d.onObserve != nil {
		return d.onObserve(r)
	}
	if r.ConfigOnly {
		return ObserveResult{State: ObserveUnknown}, nil
	}
	return ObserveResult{State: ObserveRunning, Delivered: true}, nil
}

func (d *recordingDriver) Interrupt(_ context.Context, r InterruptRequest) (InterruptResult, error) {
	d.mu.Lock()
	d.interrupts = append(d.interrupts, r)
	d.mu.Unlock()
	if d.onStop != nil {
		return d.onStop(r)
	}
	return InterruptResult{Status: InterruptInterrupted}, nil
}

type flowFixture struct {
	*Store
	driver *recordingDriver
	input  LaunchInput
	agents []InstalledAgent
}

func newFlowFixture(t *testing.T) *flowFixture {
	t.Helper()
	s, err := Open(t.Context(), filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	d := &recordingDriver{client: "test-client", scope: "local-test"}
	s.resolve = func(_ context.Context, client string) (AgentDriver, error) {
		if client != d.ID() {
			return nil, errors.New("客户端未登记")
		}
		return d, nil
	}
	s.gate = func(context.Context, string) error { return nil }
	// 手动触发到期事务，不依赖后台定时器或 sleep。
	s.scheduler = &scheduler{ctx: t.Context(), wake: make(chan struct{}, 1)}
	s.scheduler.ready.Store(true)
	t.Cleanup(func() {
		s.scheduler.workers.Wait()
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	graph := FlowInput{Name: "交接", Nodes: []FlowNode{
		{ID: "workspace-1", Kind: NodeKindWorkspace, WorkspacePath: t.TempDir()},
		{ID: "agent-1", Kind: NodeKindAgent, AgentID: d.ID(), ThinkingLevel: "high"},
		{ID: "task-1", Kind: NodeKindTask, Content: "第一步"},
	}, Edges: []FlowEdge{
		{Source: "workspace-1", Target: "agent-1", Kind: EdgeKindBind},
		{Source: "agent-1", Target: "task-1", Kind: EdgeKindBind},
	}}
	agent := InstalledAgent{ID: d.ID(), Managed: true, Installed: true, DefaultModel: "provider/first"}
	for _, id := range []string{"provider/first", "provider/second", "provider/manual", "provider/check"} {
		agent.Models = append(agent.Models, AgentModelOption{ID: id, ThinkingLevels: []string{"high", "medium", "low"}})
	}
	return &flowFixture{Store: s, driver: d, input: LaunchInput{ID: rand.Text(), Graph: graph}, agents: []InstalledAgent{agent}}
}

func (f *flowFixture) addTask(id, agent string, needs ...string) {
	g := &f.input.Graph
	if !slices.ContainsFunc(g.Nodes, func(n FlowNode) bool { return n.ID == agent }) {
		g.Nodes = append(g.Nodes, FlowNode{ID: agent, Kind: NodeKindAgent, AgentID: f.driver.ID()})
		g.Edges = append(g.Edges, FlowEdge{Source: "workspace-1", Target: agent, Kind: EdgeKindBind})
	}
	g.Nodes = append(g.Nodes, FlowNode{ID: id, Kind: NodeKindTask, Content: "任务：" + id})
	g.Edges = append(g.Edges, FlowEdge{Source: agent, Target: id, Kind: EdgeKindBind})
	for _, need := range needs {
		g.Edges = append(g.Edges, FlowEdge{Source: need, Target: id, Kind: EdgeKindFlow})
	}
}

func (f *flowFixture) launch(t *testing.T) Run {
	t.Helper()
	detail, err := f.Launch(t.Context(), f.input, f.agents)
	if err != nil {
		t.Fatal(err)
	}
	return detail.Run
}

func (f *flowFixture) read(t *testing.T, id string) Run {
	t.Helper()
	f.scheduler.workers.Wait()
	detail, err := f.GetRun(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return detail.Run
}

func (f *flowFixture) advance(t *testing.T, id string) Run {
	t.Helper()
	if _, err := f.mutateRun(t.Context(), id, nil); err != nil {
		t.Fatal(err)
	}
	return f.read(t, id)
}

func (f *flowFixture) start(t *testing.T) Run {
	t.Helper()
	return f.advance(t, f.launch(t).ID)
}

func (f *flowFixture) counts(t *testing.T, creates, sends, interrupts int) {
	t.Helper()
	f.scheduler.workers.Wait()
	d := f.driver
	if len(d.creates) != creates || len(d.sends) != sends || len(d.interrupts) != interrupts {
		t.Fatalf("创建/发送/中断次数 %d/%d/%d，期望 %d/%d/%d", len(d.creates), len(d.sends), len(d.interrupts), creates, sends, interrupts)
	}
}

func command(run Run, action, node string) Control {
	cmd := Control{CommandID: rand.Text(), ControlRevision: run.Execution.ControlRevision, Action: action, NodeID: node}
	if node != "" {
		step := run.Execution.step(node)
		cmd.TaskRevision, cmd.Turn = step.ControlRevision, step.Turn
		if action == "resume" {
			cmd.DecisionID = step.DecisionID
		}
	}
	return cmd
}

func (f *flowFixture) submit(t *testing.T, run Run, cmd Control) Run {
	t.Helper()
	if _, err := f.Control(t.Context(), run.ID, cmd); err != nil {
		t.Fatal(err)
	}
	return f.read(t, run.ID)
}

func (f *flowFixture) controlRun(t *testing.T, run Run, action, node string) Run {
	t.Helper()
	return f.submit(t, run, command(run, action, node))
}

func feedbackFor(run Run, node, kind, text string) (nativeInput, TurnFeedback) {
	step := run.Execution.step(node)
	s := run.Execution.session(step.SessionKey)
	source := nativeInput{Client: s.Client, Scope: s.Scope, MessageID: step.MessageID, SessionID: s.NativeID}
	f := TurnFeedback{RunID: run.ID, TurnID: step.Turn, EventID: rand.Text(), Kind: kind, Text: text}
	if kind == FeedbackDecision {
		f.Text, f.Decision = "", &DecisionPayload{Question: text}
	}
	return source, f
}

func (f *flowFixture) report(t *testing.T, run Run, node, kind, text string) Run {
	t.Helper()
	source, event := feedbackFor(run, node, kind, text)
	if _, err := f.feedback(t.Context(), source, event); err != nil {
		t.Fatal(err)
	}
	return f.read(t, run.ID)
}

func (f *flowFixture) observe(t *testing.T, run Run, node string, result ObserveResult) Run {
	t.Helper()
	turn := run.Execution.step(node).Turn
	if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_turns SET observe_at=1 WHERE id=?`, turn); err != nil {
		t.Fatal(err)
	}
	old := f.driver.onObserve
	f.driver.onObserve = func(r ObserveRequest) (ObserveResult, error) {
		if r.TurnID == turn {
			return result, nil
		}
		return ObserveResult{State: ObserveRunning, Delivered: true}, nil
	}
	run = f.advance(t, run.ID)
	f.driver.onObserve = old
	return run
}

func (f *flowFixture) end(t *testing.T, run Run, node, outcome string) Run {
	t.Helper()
	return f.observe(t, run, node, ObserveResult{State: ObserveEnded, Delivered: true, EndOutcome: outcome, EndIdle: "end-" + run.Execution.step(node).Turn})
}

func TestSchedule_WaitsForDeliveryAndNativeEnd(t *testing.T) {
	for _, order := range []string{"交付先到", "结束先到"} {
		t.Run(order, func(t *testing.T) {
			f := newFlowFixture(t)
			f.agents[0].DefaultModel = ""
			f.input.Graph.Nodes[2].Model = "provider/second"
			f.addTask("next", "agent-1", "task-1")
			run := f.start(t)
			if order == "交付先到" {
				run = f.report(t, run, "task-1", FeedbackFinish, "第一项产出")
				f.counts(t, 1, 1, 0)
				run = f.end(t, run, "task-1", OutcomeSucceeded)
			} else {
				run = f.end(t, run, "task-1", OutcomeSucceeded)
				f.counts(t, 1, 1, 0)
				run = f.report(t, run, "task-1", FeedbackFinish, "第一项产出")
			}
			f.counts(t, 1, 2, 0)
			first, next := f.driver.sends[0], f.driver.sends[1]
			if next.PreviousMessageID != first.MessageID || next.SessionID != first.SessionID || next.Model != "provider/second" ||
				!next.KeepModel || !strings.Contains(next.Prompt, "第一项产出") || !run.Execution.step("next").Sent {
				t.Fatalf("续接参数错误：%+v", next)
			}
		})
	}
}
