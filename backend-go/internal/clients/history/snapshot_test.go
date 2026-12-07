package history

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshot_ExcludesImagesAndThoughtsNestedInToolResults(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	raw := `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c","content":[{"type":"text","text":"PASS"},{"type":"image","source":{"media_type":"image/png","data":"private-image-bytes"}},{"type":"thinking","thinking":"private-thoughts"}]}]}}` + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	service := New()
	service.sessions["key"] = Session{Key: "key", Agent: "claude", Source: path, root: root}
	snapshot, err := service.ReadSnapshot(context.Background(), "key", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Messages) != 1 || len(snapshot.Messages[0].Blocks) != 1 {
		t.Fatalf("缺少工具结果: %#v", snapshot.Messages)
	}
	text := snapshot.Messages[0].Blocks[0].Text
	if !strings.Contains(text, "PASS") || !strings.Contains(text, "图片内容未提供") || strings.Contains(text, "private-") {
		t.Fatalf("工具结果应保留文字并排除图片和思考正文: %q", text)
	}
}

func TestSnapshot_UsesReaderRevisionAndPreservesToolsAndModel(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	raw := `{"type":"turn_context","payload":{"model":"gpt-5"}}` + "\n" +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"修复"}]}}` + "\n" +
		`{"type":"response_item","payload":{"type":"function_call","call_id":"c","name":"shell","arguments":"go test"}}` + "\n" +
		`{"type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"PASS"}}` + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	service := New()
	service.sessions["key"] = Session{Key: "key", Agent: "codex", Source: path, root: root}
	ctx := context.Background()
	snapshot, err := service.ReadSnapshot(ctx, "key", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Messages) != 3 || snapshot.Messages[1].Model != "gpt-5" || snapshot.Messages[2].Blocks[0].Text != "PASS" {
		t.Fatalf("缺少模型或工具结果: %#v", snapshot.Messages)
	}
	page, err := service.Page(ctx, "key", "", 0, 60)
	if err != nil || page.Revision != snapshot.Revision {
		t.Fatalf("阅读器和复盘必须共用修订: %v", err)
	}
	snapshot.Messages[1].Blocks[0].Text = "改变副本"
	again, err := service.ReadSnapshot(ctx, "key", "")
	if err != nil || again.Messages[1].Blocks[0].Text != "go test" {
		t.Fatalf("修改副本污染缓存: %v", err)
	}
	unchanged, err := service.ReadSnapshot(ctx, "key", snapshot.Revision)
	if err != nil || unchanged.Messages != nil || unchanged.Revision != snapshot.Revision {
		t.Fatalf("相同修订不应重复导入: %#v %v", unchanged, err)
	}
}
