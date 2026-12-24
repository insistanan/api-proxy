package agentflow

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"image"
	"image/png"
	"slices"
	"testing"
)

func TestLaunch_RejectsUnavailableAgentAndCycles(t *testing.T) {
	for name, change := range map[string]func(*flowFixture){
		"不可调度": func(f *flowFixture) { f.agents[0].Managed = false },
		"明确不支持": func(f *flowFixture) {
			f.input.Graph.Nodes[1].Model = "provider/first"
			f.agents[0].Models[0].ThinkingLevels = []string{}
		},
		"循环依赖": func(f *flowFixture) {
			f.input.Graph.Edges = append(f.input.Graph.Edges, FlowEdge{Source: "task-1", Target: "agent-1", Kind: EdgeKindFlow})
		},
		"超出次数": func(f *flowFixture) { f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 6, 10 },
		"间隔太短": func(f *flowFixture) { f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 1, 9 },
		"间隔太长": func(f *flowFixture) { f.input.Graph.Nodes[2].RetryLimit, f.input.Graph.Nodes[2].RetrySeconds = 1, 3601 },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFlowFixture(t)
			change(f)
			if _, err := f.Launch(t.Context(), f.input, f.agents); !errors.Is(err, ErrInvalid) {
				t.Fatalf("无效画布未拒绝：%v", err)
			}
			if runs, err := f.ListRuns(t.Context(), 10); err != nil || len(runs) != 0 {
				t.Fatalf("启动失败后留下运行：%v，%v", runs, err)
			}
		})
	}
}

func TestConnect_AtomicReceiptAndDeletedRequest(t *testing.T) {
	f := newFlowFixture(t)
	ctx := t.Context()
	source := f.native(t, nil)
	req := connectRequest{ID: rand.Text(), Title: "分析"}
	catalog, unsubscribe := f.SubscribeCatalog()
	defer unsubscribe()
	first, err := f.connect(ctx, source, req)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := f.connect(ctx, source, req); err != nil || again != first || len(catalog) != 1 {
		t.Fatalf("重复登记未复用回执：%+v，%v", again, err)
	}
	changed := req
	changed.Title = "另一标题"
	if _, err := f.connect(ctx, source, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("同一编号覆盖了其他内容：%v", err)
	}
	changed = req
	changed.ID = rand.Text()
	if _, err := f.connect(ctx, source, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("同一原生输入被重复接入：%v", err)
	}
	run := f.advance(t, first.RunID)
	run = f.report(t, run, "task-1", FeedbackFinish, "已交付")
	run = f.end(t, run, "task-1", OutcomeSucceeded)
	if err := f.DeleteRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	for _, replay := range []connectRequest{req, changed} {
		if _, err := f.connect(ctx, source, replay); !errors.Is(err, ErrConflict) {
			t.Fatalf("已删除运行被重新登记：%v", err)
		}
	}
	f.counts(t, 0, 0, 0)
}

func TestConnect_OccupancyUsesClientAndInstance(t *testing.T) {
	f := newFlowFixture(t)
	ctx := t.Context()
	source := f.native(t, nil)
	connect := func() error {
		_, err := f.connect(ctx, source, connectRequest{ID: rand.Text(), Title: "占用", NewRun: true})
		return err
	}
	if err := connect(); err != nil {
		t.Fatal(err)
	}
	source.MessageID = "msg_new"
	if err := connect(); !errors.Is(err, errOccupied) {
		t.Fatalf("同一实例同一原生会话被并发占用：%v", err)
	}
	f.resolve = func(_ context.Context, client string) (AgentDriver, error) {
		return &recordingDriver{client: client, scope: source.Scope}, nil
	}
	source.Client = "other-client"
	if err := connect(); err != nil {
		t.Fatal(err)
	}
	source.Client, source.Scope = f.driver.ID(), "other-instance"
	if err := connect(); err != nil {
		t.Fatal(err)
	}
	if runs, err := f.ListRuns(ctx, 10); err != nil || len(runs) != 3 {
		t.Fatalf("占用冲突时未回滚整笔登记：%v，%v", runs, err)
	}
}

func testImage(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestConnect_PreviewsOnlyOnOriginalInput(t *testing.T) {
	f := newFlowFixture(t)
	p := relayPlan()
	source := f.native(t, p)
	pic := testImage(t)
	source.Images, source.MissingImages = [][]byte{pic, pic, []byte("not an image")}, 1
	r, err := f.connect(t.Context(), source, connectRequest{ID: rand.Text(), Title: "图片", Plan: p})
	if err != nil {
		t.Fatal(err)
	}
	run := f.advance(t, r.RunID)
	ids := run.Execution.Plan.Tasks[0].Images
	if len(ids) != 1 || r.MissingImages != 2 || run.Execution.Steps[0].MissingImages != 2 {
		t.Fatalf("图片去重或缺失数不符：%v，%+v", ids, r)
	}
	if data, err := f.Image(ids[0]); err != nil || !bytes.Equal(data, pic) {
		t.Fatalf("无法预览原图：%v", err)
	}
	f.counts(t, 0, 0, 0)
	run = f.report(t, run, "design", FeedbackFinish, "首项完成")
	f.end(t, run, "design", OutcomeSucceeded)
	f.counts(t, 1, 1, 0)
	if len(f.driver.sends[0].Images) != 0 {
		t.Fatal("下游不应附带原生首轮图片")
	}
}

func TestPlan_EquivalentSessionQueuesAndDependencies(t *testing.T) {
	f := newFlowFixture(t)
	p := relayPlan()
	native, err := compileNativePlan(t.Context(), f.native(t, p), "接力", "turn", p)
	if err != nil {
		t.Fatal(err)
	}
	g := &f.input.Graph
	g.Nodes, g.Edges = g.Nodes[:1], nil
	for _, task := range p.Tasks {
		f.addTask(task.ID, task.Session, task.Needs...)
		n := &g.Nodes[len(g.Nodes)-1]
		n.Content, n.Model, n.ThinkingLevel = task.Input, task.Model, task.ThinkingLevel
	}
	canvas := f.launch(t).Execution
	if len(canvas.Sessions) != len(native.Sessions) || len(canvas.Steps) != len(native.Steps) {
		t.Fatalf("两入口计划规模不同：%+v", canvas)
	}
	for i, step := range canvas.Steps {
		want := native.Steps[i]
		if step.NodeID != want.NodeID || step.Workspace != want.Workspace || step.Model != want.Model || step.ThinkingLevel != want.ThinkingLevel ||
			!slices.Equal(step.Needs, want.Needs) || !slices.Equal(canvas.session(step.SessionKey).queue, native.session(want.SessionKey).queue) {
			t.Fatalf("第 %d 项会话、依赖或模型策略不一致：%+v，%+v", i, step, want)
		}
	}
}
