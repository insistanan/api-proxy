package agentflow

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// 只记录网关实际发出的操作。测试显式写回投递与结束信号，不连接原生客户端。
type recordingDriver struct{ calls chan operation }

func (d recordingDriver) ID() string                 { return "test-client" }
func (d recordingDriver) Accepts(script string) bool { return script == "test-script" }
func (d recordingDriver) Start(_ context.Context, r TurnRequest) error {
	d.calls <- operation{"start", d.ID(), r}
	return nil
}
func (d recordingDriver) Resume(_ context.Context, r TurnRequest) error {
	d.calls <- operation{"resume", d.ID(), r}
	return nil
}
func (d recordingDriver) Cancel(_ context.Context, r TurnRequest) error {
	d.calls <- operation{"interrupt", d.ID(), r}
	return nil
}
func (d recordingDriver) Observe(_ context.Context, r TurnRequest) error {
	d.calls <- operation{"observe", d.ID(), r}
	return nil
}

type flowFixture struct {
	*Store
	driver recordingDriver
	input  LaunchInput
	agents []InstalledAgent
}

func newFlowFixture(t *testing.T) *flowFixture {
	t.Helper()
	store, err := Open(t.Context(), filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	driver := recordingDriver{make(chan operation, 16)}
	store.resolve = func(_ context.Context, client string) (AgentDriver, error) {
		if client != driver.ID() {
			return nil, errors.New("客户端未登记")
		}
		return driver, nil
	}
	store.scheduler = &scheduler{ctx: t.Context()}
	store.scheduler.ready.Store(true)
	t.Cleanup(func() {
		store.scheduler.workers.Wait()
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return &flowFixture{
		Store: store, driver: driver,
		input:  LaunchInput{ID: "request-0123456789", Graph: buildSingleAgentGraph("交接", driver.ID(), "", "high", t.TempDir(), "第一步")},
		agents: []InstalledAgent{{ID: driver.ID(), Installed: true, Managed: true, DefaultModel: "provider/first"}},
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

func (f *flowFixture) advanceRun(t *testing.T, run Run, action, node string) Run {
	t.Helper()
	var next Run
	var err error
	if action == "" {
		next, err = f.advance(t.Context(), run.ID, nil)
	} else {
		next, err = f.Control(t.Context(), run.ID, Control{Revision: run.UpdatedAt, Action: action, NodeID: node})
	}
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func (f *flowFixture) expectCall(t *testing.T, action string) TurnRequest {
	t.Helper()
	f.scheduler.workers.Wait()
	select {
	case op := <-f.driver.calls:
		if op.action != action || action == "" {
			t.Fatalf("收到 %q，希望 %q", op.action, action)
		}
		return op.request
	default:
		if action != "" {
			t.Fatalf("缺少 %s 操作", action)
		}
		return TurnRequest{}
	}
}

func (f *flowFixture) notify(t *testing.T, id, phase, report, detail string) {
	t.Helper()
	result, err := f.db.ExecContext(t.Context(), `UPDATE flow_turns SET phase=?,report=?,detail=?,session_id='session-a',message_id=?,dirty=1 WHERE id=?`, phase, report, detail, "message-"+id, id)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("登记轮次信号：%d, %v", n, err)
	}
}

func TestLaunch_RejectsUnavailableAgentAndCycles(t *testing.T) {
	f := newFlowFixture(t)
	f.agents[0].Managed = false
	if _, err := f.Launch(t.Context(), f.input, f.agents); !errors.Is(err, ErrInvalid) {
		t.Fatalf("未准入仍能启动：%v", err)
	}
	f.agents[0].Managed = true
	f.input.Graph.Edges = append(f.input.Graph.Edges, FlowEdge{Source: "task-1", Target: "agent-1", Kind: EdgeKindFlow})
	if _, err := f.Launch(t.Context(), f.input, f.agents); !errors.Is(err, ErrInvalid) {
		t.Fatalf("循环依赖未拒绝：%v", err)
	}
	if runs, err := f.ListRuns(t.Context(), 10); err != nil || len(runs) != 0 {
		t.Fatalf("启动失败后留下运行：%v, %v", runs, err)
	}
}

func TestSchedule_WaitsForDeliveryAndNativeEnd(t *testing.T) {
	for _, tc := range []struct {
		name, model, level, want    string
		changeModel, changeThinking bool
	}{
		{"沿用上一步模型", "", "", "provider/override", false, false},
		{"仅修改思考等级", "", "low", "provider/override", false, true},
		{"显式换模型", "provider/second", "", "provider/second", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFlowFixture(t)
			g := &f.input.Graph
			// 无客户端默认模型也能沿用首个任务指定的实际模型。
			f.agents[0].DefaultModel = ""
			g.Nodes[2].Model = "provider/override"
			g.Nodes = append(g.Nodes, FlowNode{ID: "next", Kind: NodeKindTask, Content: "第二步", Model: tc.model, ThinkingLevel: tc.level})
			g.Edges = append(g.Edges, FlowEdge{Source: "agent-1", Target: "next", Kind: EdgeKindBind}, FlowEdge{Source: "task-1", Target: "next", Kind: EdgeKindFlow})
			run := f.advanceRun(t, f.launch(t), "", "")
			first := f.expectCall(t, "start")
			f.notify(t, first.ID, "running", EventCompleted, "第一步产出")
			run = f.advanceRun(t, run, "", "")
			f.expectCall(t, "")
			if run.Execution.step("task-1").Status != RunStatusRunning {
				t.Fatal("原生对话未结束就已完成")
			}
			f.notify(t, first.ID, "succeeded", EventCompleted, "第一步产出")
			run = f.advanceRun(t, run, "", "")
			next := f.expectCall(t, "resume")
			if next.SessionID != "session-a" || next.Previous != "message-"+first.ID || !strings.Contains(next.Prompt, "第一步产出") ||
				next.Model != tc.want || next.AllowModelChange != tc.changeModel || next.AllowThinkingChange != tc.changeThinking {
				t.Fatalf("续接参数错误：%+v", next)
			}
			f.notify(t, next.ID, "succeeded", EventCompleted, "第二步产出")
			run = f.advanceRun(t, run, "", "")
			if run.Status != RunStatusCompleted || run.CompletedAt == 0 || !strings.Contains(run.Summary, "第二步产出") {
				t.Fatalf("交付未结算：%+v", run)
			}
			f.expectCall(t, "")
		})
	}
}

func TestControl_RejectsStaleRevisionAndWaitsForInterruption(t *testing.T) {
	f := newFlowFixture(t)
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	f.notify(t, first.ID, "running", "", "")
	paused := f.advanceRun(t, run, "pause", "task-1")
	if paused.Status != "pausing" || f.expectCall(t, "interrupt").ID != first.ID {
		t.Fatal("未确认停止就标记为已暂停，或中断了其他轮次")
	}
	if _, err := f.Control(t.Context(), run.ID, Control{Revision: run.UpdatedAt, Action: "stop"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("未拒绝过期控制：%v", err)
	}
	f.notify(t, first.ID, "interrupted", "", "")
	paused = f.advanceRun(t, paused, "", "")
	paused = f.advanceRun(t, paused, "pause", "")
	paused = f.advanceRun(t, paused, "resume", "")
	if paused.Execution.step("task-1").Status != "paused" {
		t.Fatal("整编排继续唤醒了单独暂停的任务")
	}
	f.expectCall(t, "")
	f.advanceRun(t, paused, "resume", "task-1")
	next := f.expectCall(t, "resume")
	if next.Prompt != "继续" || next.Model != first.Model || next.AllowModelChange || next.SessionID != "session-a" {
		t.Fatalf("未使用原会话和原模型继续：%+v", next)
	}
}

func TestRecovery_OnlyObservesAndHoldsScheduling(t *testing.T) {
	f := newFlowFixture(t)
	f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 2, 10
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	f.notify(t, first.ID, "running", "", "")
	f.scheduler.ready.Store(false)
	if err := f.tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := f.expectCall(t, "observe"); got.ID != first.ID || got.Prompt != "" {
		t.Fatalf("恢复时重发了任务：%+v", got)
	}
	f.notify(t, first.ID, "failed", "", "")
	run = f.advanceRun(t, run, "", "")
	if run.Execution.Control != "hold" || run.Execution.step("task-1").Status != "interrupted" {
		t.Fatalf("恢复期间不应自动继续：%+v", run.Execution)
	}
	run = f.advanceRun(t, run, "resume", "")
	if run.Execution.Control != "" || run.Execution.step("task-1").RetryAt != 0 {
		t.Fatal("解除重启暂停不应恢复自动重试")
	}
	f.expectCall(t, "")
}
