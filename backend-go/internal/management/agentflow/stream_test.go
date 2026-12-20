package agentflow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func streamJSON(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestStreamCommittedProgress(t *testing.T) {
	f := newFlowFixture(t)
	f.addTask("next", "agent-1", "task-1")
	before := f.start(t)
	catalog, stopCatalog := f.SubscribeCatalog()
	defer stopCatalog()
	detail, stopRun := f.SubscribeRun(before.ID)
	defer stopRun()
	source, event := feedbackFor(before, "task-1", FeedbackProgress, "整理进展")
	for range 2 {
		if _, err := f.feedback(t.Context(), source, event); err != nil {
			t.Fatal(err)
		}
	}
	after := f.read(t, before.ID)
	if len(catalog) != 1 || len(detail) != 1 || after.Revision != before.Revision+1 {
		t.Fatalf("同一反馈应只提交和发布一次：目录 %d，详情 %d，修订 %d → %d", len(catalog), len(detail), before.Revision, after.Revision)
	}
	items, err := f.ListRuns(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	msg := <-catalog
	if msg.Kind != "run_upsert" || msg.Run == nil || len(items) != 1 || items[0] != *msg.Run || items[0].Revision != after.Revision || items[0].TaskCount != 2 {
		t.Fatalf("目录与已提交快照不一致：%+v，%+v", msg, items)
	}
	for _, key := range []string{"graph", "execution", "workspace", "prompt", "sessionId", "delivery", "summary"} {
		if bytes.Contains(streamJSON(t, msg), []byte(`"`+key+`":`)) {
			t.Fatalf("目录含详情字段 %s", key)
		}
	}
	d := <-detail
	if d.Kind != "delta" || d.RunID != before.ID || d.RunDelta == nil || d.BaseRevision != before.Revision || d.Revision != after.Revision ||
		len(d.Steps) != 1 || d.Steps[0].NodeID != "task-1" || d.Steps[0].Progress != event.Text || len(d.Sessions) != 0 ||
		d.EventCount != after.EventCount || len(d.Events) != after.EventCount-before.EventCount || d.ControlRevision != before.Execution.ControlRevision {
		t.Fatalf("详情增量与进展不符：%s", streamJSON(t, d))
	}
}

func TestStreamSlowSubscriber(t *testing.T) {
	b := newBroker()
	defer b.close()
	slow, cancel := b.runs.subscribe("a")
	defer cancel()
	fast, stop := b.runs.subscribe("a")
	defer stop()
	other, unsubscribe := b.runs.subscribe("b")
	defer unsubscribe()
	for i := range subscriberBuffer + 1 {
		msg := RunMessage{Kind: "delta", RunID: "a", RunDelta: &RunDelta{Revision: int64(i + 1)}}
		b.runs.publish("a", msg)
		if len(fast) != 1 || <-fast != msg || len(other) != 0 {
			t.Fatal("其他运行或正常订阅者受到慢订阅者影响")
		}
	}
	if len(slow) != subscriberBuffer {
		t.Fatal("慢订阅者未保留溢出前的消息")
	}
	for range subscriberBuffer {
		<-slow
	}
	select {
	case _, ok := <-slow:
		if ok {
			t.Fatal("溢出后仍发送增量")
		}
	default:
		t.Fatal("慢订阅者未断开，无法重新读取快照")
	}
}

// 固定合成样本只比较相同运行的全量与增量 JSON，不计 HTTP、压缩和 SSE 分帧。
func TestStreamPayloadSizes(t *testing.T) {
	const stamp = 1700000000000
	f := newFlowFixture(t)
	for i := 2; i <= 20; i++ {
		f.addTask(fmt.Sprintf("task-%d", i), "agent-1", fmt.Sprintf("task-%d", i-1))
	}
	graph := f.input.Graph
	for i := range graph.Nodes {
		n := &graph.Nodes[i]
		switch n.Kind {
		case NodeKindWorkspace:
			n.WorkspacePath = "/sample"
		case NodeKindTask:
			n.Content = strings.Repeat("x", 1024)
		}
	}
	e := &Execution{Plan: &Plan{Version: PlanVersion, Title: "sample"}, Actions: []string{"pause", "stop"}, ControlRevision: 1}
	e.Plan.Sessions = []SessionSpec{{ID: "s", Kind: "new", Client: "sample", Workspace: "/sample", Model: "example/model", ThinkingLevel: "high"}}
	e.Sessions = []*Session{{ID: "s", Kind: "new", Client: "sample", Workspace: "/sample", NativeID: "ses_sample"}}
	for i := 1; i <= 20; i++ {
		id := fmt.Sprintf("task-%d", i)
		task := TaskSpec{ID: id, Session: "s", Input: strings.Repeat("x", 1024)}
		if i > 1 {
			task.Needs = []string{fmt.Sprintf("task-%d", i-1)}
		}
		e.Plan.Tasks = append(e.Plan.Tasks, task)
		e.Steps = append(e.Steps, Step{NodeID: id, SessionKey: "s", Client: "sample", Workspace: "/sample", Needs: task.Needs,
			Status: "pending", Actions: []string{"pause", "stop"}, ControlRevision: 1})
	}
	e.Steps[0].Sent, e.Steps[0].Status = true, RunStatusRunning
	before := captureView(e)
	e.Steps[0].Progress = "整理进展"
	r := Run{ID: "sample", Source: RunSourceWeb, Title: "sample", Status: RunStatusRunning, Graph: &graph, Execution: e,
		Revision: 2, CreatedAt: stamp, UpdatedAt: stamp + 1, TaskCount: len(e.Steps), EventCount: 1}
	u := update{Run: r, events: []RunEvent{{ID: 1, RunID: r.ID, NodeID: "task-1", Type: "delta_text", Text: e.Steps[0].Progress, CreatedAt: r.UpdatedAt}}}
	summary, cancel := f.SubscribeCatalog()
	defer cancel()
	f.broker.upsert(r)
	if len(summary) != 1 {
		t.Fatal("未生成样本目录消息")
	}
	catalog := len(streamJSON(t, <-summary))
	fullCatalog := len(streamJSON(t, map[string]any{"kind": "run_upsert", "run": r}))
	delta := len(streamJSON(t, u.delta(before)))
	fullEvent := len(streamJSON(t, map[string]any{"kind": "event", "run": r, "event": u.events[0]}))
	t.Logf("UTF-8 JSON 字节数，目录单项全量 %d，摘要 %d，进展全量 %d，增量 %d", fullCatalog, catalog, fullEvent, delta)
	if catalog >= fullCatalog || delta >= fullEvent {
		t.Fatal("固定样本未减少传输量")
	}
}

func TestRunDeltaPreservesZeroControlAndSummary(t *testing.T) {
	msg := RunMessage{
		Kind:     "delta",
		RunID:    "run-1",
		RunDelta: &RunDelta{BaseRevision: 1, Revision: 2, Status: RunStatusRunning, Control: "", Summary: "", Actions: []string{}, Steps: []Step{}, Sessions: []Session{}, Events: []RunEvent{}},
	}
	raw := streamJSON(t, msg)
	if !bytes.Contains(raw, []byte(`"control":""`)) || !bytes.Contains(raw, []byte(`"summary":""`)) {
		t.Fatalf("RunDelta 未保留零值 control 或 summary：%s", raw)
	}
	deleted := streamJSON(t, RunMessage{Kind: "run_deleted", RunID: "run-1"})
	if bytes.Contains(deleted, []byte(`"control"`)) || bytes.Contains(deleted, []byte(`"summary"`)) {
		t.Fatalf("删除消息携带了 RunDelta 字段：%s", deleted)
	}
}
