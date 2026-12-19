package agentflow

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
)

func TestCreateFlowAndLaunch_StableRequestSurvivesDeletion(t *testing.T) {
	f := newFlowFixture(t)
	ctx := t.Context()
	flow, err := f.CreateFlow(ctx, f.input.ID, f.input.Graph)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := f.CreateFlow(ctx, f.input.ID, f.input.Graph); err != nil || again.UpdatedAt != flow.UpdatedAt || again.ID != flow.ID {
		t.Fatalf("新建画布未复用原结果：%+v, %v", again, err)
	}
	changed := f.input.Graph
	changed.Name = "另一份草稿"
	if _, err := f.CreateFlow(ctx, f.input.ID, changed); !errors.Is(err, ErrConflict) {
		t.Fatalf("相同编号覆盖了另一份草稿：%v", err)
	}
	f.input.FlowID = flow.ID
	run := f.launch(t)
	if again := f.launch(t); again.ID != run.ID || again.UpdatedAt != run.UpdatedAt {
		t.Fatal("同一启动请求未复用原结果")
	}
	if _, err := f.Launch(ctx, LaunchInput{ID: f.input.ID, FlowID: flow.ID, Graph: changed}, f.agents); !errors.Is(err, ErrConflict) {
		t.Fatalf("不同快照共享了启动编号：%v", err)
	}
	if err := f.DeleteFlow(ctx, flow.ID, flow.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	if _, err := f.CreateFlow(ctx, flow.ID, f.input.Graph); !errors.Is(err, ErrConflict) {
		t.Fatalf("重新创建了已删除的画布：%v", err)
	}
	if err := f.DeleteRun(ctx, run.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("未完成的受管任务被删除：%v", err)
	}
	if _, _, err := f.AppendEvent(ctx, run.ID, AppendEventInput{Type: EventCompleted, Text: "旧版上报"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("旧上报入口写入了受管任务：%v", err)
	}
	run = f.advanceRun(t, run, "stop", "")
	if run.CompletedAt == 0 || run.Status != RunStatusCancelled {
		t.Fatal("未派发任务应直接取消")
	}
	if err := f.DeleteRun(ctx, run.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Launch(ctx, f.input, f.agents); !errors.Is(err, ErrConflict) {
		t.Fatalf("重新派发了已删除的运行：%v", err)
	}
	f.expectCall(t, "")
}

func TestTemplate_SharingRemovesPathsAndOnlyConfirmedZipWritesImages(t *testing.T) {
	src, dst := newFlowFixture(t), newFlowFixture(t)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	id, err := src.PutImage(picture.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	graph := src.input.Graph
	workspace := graph.Nodes[0].WorkspacePath
	graph.Nodes[2].Images = []string{id}
	graph.Nodes[2].Paths = []string{"private-file.txt"}
	for _, format := range []string{"code", "json", "zip"} {
		raw, err := src.ExportTemplate(graph, format)
		if err != nil {
			t.Fatal(err)
		}
		preview, err := dst.ImportTemplate(raw, false)
		if err != nil {
			t.Fatalf("预览 %s：%v", format, err)
		}
		if preview.Nodes[0].WorkspacePath != "{{工作区-workspace-1}}" || len(preview.Nodes[2].Paths) != 0 || (len(preview.Nodes[2].Images) != 0) != (format == "zip") {
			t.Fatalf("模板导出范围错误：%+v", preview.Nodes)
		}
		if _, err := dst.Image(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("预览不应写入图片：%v", err)
		}
		if _, err := dst.ImportTemplate(raw, true); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := dst.Image(id); err != nil || !bytes.Equal(data, picture.Bytes()) {
		t.Fatalf("ZIP 未保留原图：%v", err)
	}
	if graph.Nodes[0].WorkspacePath != workspace || len(graph.Nodes[2].Paths) != 1 || len(graph.Nodes[2].Images) != 1 {
		t.Fatal("导出修改了原画布")
	}
	if flows, err := dst.ListFlows(t.Context()); err != nil || len(flows) != 0 {
		t.Fatalf("导入不应自动保存：%+v, %v", flows, err)
	}
	dst.expectCall(t, "")
}

func TestImportTemplate_RejectsMissingAssetsAndInvalidVersions(t *testing.T) {
	f := newFlowFixture(t)
	prefix := `{"format":"api-proxy.agent-flow","version":1,"graph":{"name":"模板","nodes":[{"kind":"task","id":"task","images":["`
	for _, raw := range []string{prefix + strings.Repeat("a", 64) + `.png"]}]}}`, `{"format":"api-proxy.agent-flow","version":2}`, "APXF1.broken"} {
		if _, err := f.ImportTemplate([]byte(raw), true); !errors.Is(err, ErrInvalid) {
			t.Fatalf("接受了无效模板：%v", err)
		}
	}
}
