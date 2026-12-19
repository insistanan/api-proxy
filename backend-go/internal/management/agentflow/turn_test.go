package agentflow

import (
	"errors"
	"testing"
)

func TestResume_UnsentModelChangeKeepsDecisionAndLastDeliveredModel(t *testing.T) {
	f := newFlowFixture(t)
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	f.notify(t, first.ID, "succeeded", EventDecisionNeeded, `{"question":"选择哪个方案？"}`)
	run = f.advanceRun(t, run, "", "")
	if run.Status != RunStatusWaitingDecision {
		t.Fatal("没有进入等待决策")
	}
	cmd := Control{Revision: run.UpdatedAt, Action: "resume", NodeID: "task-1", Model: "provider/manual", Input: "用方案 A"}
	run, err := f.Control(t.Context(), run.ID, cmd)
	if err != nil {
		t.Fatal(err)
	}
	attempt := f.expectCall(t, "resume")
	step := run.Execution.step(cmd.NodeID)
	if step.Model != first.Model || step.RequestedModel != cmd.Model || attempt.Model != cmd.Model || !attempt.AllowModelChange || attempt.Prompt != cmd.Input {
		t.Fatalf("待投递的换模请求不正确：%+v, %+v", step, attempt)
	}
	f.notify(t, attempt.ID, "unsent", "", "")
	run = f.advanceRun(t, run, "", "")
	step = run.Execution.step(cmd.NodeID)
	if step.RequestedModel != "" || step.Model != first.Model || step.MessageID != "message-"+first.ID || step.Input != cmd.Input || step.Decision == nil {
		t.Fatalf("未投递却覆盖了原轮次或丢失了回答：%+v", step)
	}
	cmd.Revision, cmd.Model, cmd.Input = run.UpdatedAt, "", ""
	if _, err := f.Control(t.Context(), run.ID, cmd); !errors.Is(err, ErrInvalid) {
		t.Fatalf("没有回答也能继续：%v", err)
	}
	cmd.Input = "改用方案 B"
	run, err = f.Control(t.Context(), run.ID, cmd)
	if err != nil {
		t.Fatal(err)
	}
	confirmed := f.expectCall(t, "resume")
	if confirmed.AllowModelChange || confirmed.Model != first.Model || confirmed.Previous != "message-"+first.ID || confirmed.Prompt != cmd.Input {
		t.Fatalf("换模授权被继承：%+v", confirmed)
	}
	f.notify(t, confirmed.ID, "running", "", "")
	run = f.advanceRun(t, run, "", "")
	if got := run.Execution.step(cmd.NodeID); got.Decision != nil || got.Input != "" {
		t.Fatalf("确认投递后仍在等待旧回答：%+v", got)
	}
}

func TestResume_ManualModelRemainsSelectedForRetryAndHandoff(t *testing.T) {
	f := newFlowFixture(t)
	g := &f.input.Graph
	g.Nodes[1].Model = "provider/initial"
	g.Nodes[2].RetryLimit, g.Nodes[2].RetrySeconds = 1, 10
	g.Nodes = append(g.Nodes, FlowNode{ID: "next", Kind: NodeKindTask, Content: "第二步"})
	g.Edges = append(g.Edges, FlowEdge{Source: "agent-1", Target: "next", Kind: EdgeKindBind})
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	f.notify(t, first.ID, "interrupted", "", "")
	run = f.advanceRun(t, run, "", "")
	cmd := Control{Revision: run.UpdatedAt, Action: "resume", NodeID: "task-1", Model: "provider/manual"}
	run, err := f.Control(t.Context(), run.ID, cmd)
	if err != nil {
		t.Fatal(err)
	}
	manual := f.expectCall(t, "resume")
	if first.Model != "provider/initial" || !manual.AllowModelChange || manual.Model != cmd.Model {
		t.Fatalf("未采用用户指定模型：%+v", manual)
	}
	f.notify(t, manual.ID, "failed", "", "")
	run = f.advanceRun(t, run, "", "")
	if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_jobs SET state=json_set(state,'$.steps[0].retryAt',1) WHERE run_id=?`, run.ID); err != nil {
		t.Fatal(err)
	}
	run = f.advanceRun(t, run, "", "")
	retry := f.expectCall(t, "resume")
	f.notify(t, retry.ID, "succeeded", EventCompleted, "已处理")
	f.advanceRun(t, run, "", "")
	next := f.expectCall(t, "resume")
	for _, got := range []TurnRequest{retry, next} {
		if got.Model != cmd.Model || got.AllowModelChange || got.SessionID != manual.SessionID {
			t.Fatalf("自动继续或接力切回了初始模型：%+v", got)
		}
	}
	f.expectCall(t, "")
}

func TestSchedule_NativeInterruptionAfterDeliveryBlocksHandoff(t *testing.T) {
	for _, phase := range []string{"interrupted", "superseded", "failed"} {
		t.Run(phase, func(t *testing.T) {
			f := newFlowFixture(t)
			graph := &f.input.Graph
			graph.Nodes = append(graph.Nodes, FlowNode{ID: "task-2", Kind: NodeKindTask, Content: "复核", Model: "example/review"})
			graph.Edges = append(graph.Edges, FlowEdge{Source: "agent-1", Target: "task-2", Kind: EdgeKindBind},
				FlowEdge{Source: "task-1", Target: "task-2", Kind: EdgeKindFlow})
			run := f.advanceRun(t, f.launch(t), "", "")
			first := f.expectCall(t, "start")
			f.notify(t, first.ID, phase, EventCompleted, "待确认的交付")
			run = f.advanceRun(t, run, "", "")
			if step := run.Execution.step("task-1"); step.Status != "interrupted" || step.Delivery != "待确认的交付" {
				t.Fatalf("原生异常结束后未保留交付供核对：%+v", step)
			}
			f.expectCall(t, "")
		})
	}
}

func TestRetry_RequiresConfirmedEndAndNeverChangesModel(t *testing.T) {
	for _, tc := range []struct{ phase, status string }{
		{"unknown", "unknown"}, {"interrupted", "interrupted"}, {"superseded", "interrupted"},
		{"unsent", "interrupted"}, {"succeeded", "retrying"}, {"failed", "retrying"},
	} {
		t.Run(tc.phase, func(t *testing.T) {
			f := newFlowFixture(t)
			f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 1, 10
			run := f.advanceRun(t, f.launch(t), "", "")
			first := f.expectCall(t, "start")
			f.notify(t, first.ID, tc.phase, "", "")
			run = f.advanceRun(t, run, "", "")
			step := run.Execution.step("task-1")
			if step.Status != tc.status {
				t.Fatalf("得到 %s，希望 %s", step.Status, tc.status)
			}
			f.expectCall(t, "")
			if tc.status != "retrying" {
				if step.RetryAt != 0 {
					t.Fatal("未核实或人工中断的轮次不应预约自动继续")
				}
				return
			}
			if step.RetryAt != run.UpdatedAt+10000 {
				t.Fatal("自动继续间隔不符")
			}
			if _, err := f.db.ExecContext(t.Context(), `UPDATE flow_jobs SET state=json_set(state,'$.steps[0].retryAt',1) WHERE run_id=?`, run.ID); err != nil {
				t.Fatal(err)
			}
			run = f.advanceRun(t, run, "", "")
			retry := f.expectCall(t, "resume")
			if retry.AllowModelChange || retry.AllowThinkingChange || retry.Model != first.Model || retry.Thinking != first.Thinking || retry.SessionID != "session-a" || retry.Prompt != "继续" {
				t.Fatalf("自动继续改变了模型、会话或输入：%+v", retry)
			}
			f.notify(t, retry.ID, "failed", "", "")
			run = f.advanceRun(t, run, "", "")
			if run.Status != "interrupted" || run.Execution.step("task-1").Retries != 1 {
				t.Fatal("没有遵守自动继续上限")
			}
			f.expectCall(t, "")
		})
	}
}

func TestStop_BlocksDependentsNotIndependentWork(t *testing.T) {
	f := newFlowFixture(t)
	g := &f.input.Graph
	for _, id := range []string{"dependent", "independent"} {
		g.Nodes = append(g.Nodes, FlowNode{ID: id, Kind: NodeKindTask, Content: id})
		g.Edges = append(g.Edges, FlowEdge{Source: "agent-1", Target: id, Kind: EdgeKindBind})
	}
	g.Edges = append(g.Edges, FlowEdge{Source: "task-1", Target: "dependent", Kind: EdgeKindFlow})
	run := f.advanceRun(t, f.launch(t), "", "")
	first := f.expectCall(t, "start")
	f.expectCall(t, "")
	f.notify(t, first.ID, "sending", "", "")
	run = f.advanceRun(t, run, "stop", "task-1")
	if run.Status != "stopping" {
		t.Fatal("没有等待投递结果")
	}
	f.expectCall(t, "")
	f.notify(t, first.ID, "interrupted", "", "")
	run = f.advanceRun(t, run, "", "")
	if run.Execution.step("dependent").Status != "blocked" || run.Execution.step("task-1").Status != RunStatusCancelled {
		t.Fatalf("停止未阻断下游：%+v", run.Execution)
	}
	if got := f.expectCall(t, "resume"); got.ID != run.Execution.step("independent").Turn || got.SessionID != "session-a" {
		t.Fatal("同一工作区的独立步骤不应被阻断")
	}
}
