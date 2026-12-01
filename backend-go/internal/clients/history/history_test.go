package history

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
	"github.com/tidwall/gjson"
)

func TestReadMessages_PiUsesActiveBranchAndLatestRecord(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	raw := strings.Join([]string{
		`{"type":"session","id":"session"}`,
		`{"type":"message","id":"root","parentId":null,"message":{"role":"user","content":"开始"}}`,
		`{"type":"message","id":"old","parentId":"root","message":{"role":"assistant","content":"旧分支"}}`,
		`{"type":"message","id":"new","parentId":"root","message":{"role":"assistant","content":"未完成"}}`,
		`{"type":"message","id":"new","parentId":"root","message":{"role":"assistant","content":"完成"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	messages, notices, err := readMessages(context.Background(), Session{Agent: "pi", Source: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(notices) != 0 || len(messages) != 2 || messageText(messages[1]) != "完成" {
		t.Fatalf("活动分支解析错误: %#v / %v", messages, notices)
	}
}

func TestReadMessages_ClaudePreservesChunksSharingModelMessageID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	raw := `{"type":"assistant","uuid":"part-1","message":{"id":"same","content":[{"type":"text","text":"说明"}]}}` + "\n" +
		`{"type":"assistant","uuid":"part-2","message":{"id":"same","content":[{"type":"tool_use","id":"call","name":"read","input":{"path":"a"}}]}}` + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	messages, _, err := readMessages(context.Background(), Session{Agent: "claude", Source: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || messages[1].Blocks[0].Kind != "tool_call" {
		t.Fatalf("共享模型消息 ID 的分段被丢弃: %#v", messages)
	}
}

func TestReadJSONL_ZstdFramesAndIncompleteTail(t *testing.T) {
	encoder, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	first := encoder.EncodeAll([]byte("{\"id\":1}\n"), nil)
	second := encoder.EncodeAll([]byte("{\"id\":2}\n"), nil)
	path := filepath.Join(t.TempDir(), "session.v1.jsonl.zstd")
	if err := os.WriteFile(path, append(first, second...), 0600); err != nil {
		t.Fatal(err)
	}
	count := 0
	if err := readJSONL(context.Background(), path, maxSourceBytes, true, func(gjson.Result) error { count++; return nil }); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("未读取所有压缩帧: %d", count)
	}
	if err := os.WriteFile(path, append(first, second[:len(second)-2]...), 0600); err != nil {
		t.Fatal(err)
	}
	if err := readJSONL(context.Background(), path, maxSourceBytes, true, func(gjson.Result) error { return nil }); err == nil {
		t.Fatal("截断压缩帧必须显式报错")
	}
}

func TestPage_ContentRevisionAndUnicodeOffset(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	raw := `{"type":"user","uuid":"u","message":{"content":"你好🌳world"}}` + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	service := New()
	service.sessions["key"] = Session{Key: "key", Agent: "claude", Source: path, root: root}
	page, err := service.Page(context.Background(), "key", "", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	text, total, err := service.Content(context.Background(), "key", page.Revision, 0, 0, 2, 1)
	if err != nil || text != "🌳" || total != 8 {
		t.Fatalf("字符偏移错误: %q %d %v", text, total, err)
	}
	if err := os.WriteFile(path, []byte(raw+raw), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.Content(context.Background(), "key", page.Revision, 0, 0, 0, 10); err == nil {
		t.Fatal("旧修订不能读取更新后的内容")
	}
}

func TestParseRecord_DSHHidesReplacementSurface(t *testing.T) {
	record := gjson.Parse(`{"type":"user/message","surfaceOp":{"op":"replace","startSeq":1,"endSeq":3},"data":{"id":"summary","content":[{"type":"text","text":"模型压缩摘要"}]}}`)
	if messages := parseRecord("dsh", record); len(messages) != 0 {
		t.Fatalf("模型替换记录不应重复显示: %#v", messages)
	}
}

func TestPage_DSHGenerationChangeKeepsSessionKey(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "project", "session")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	firstPath := filepath.Join(dir, "session.v1.jsonl")
	secondPath := filepath.Join(dir, "session.v2.jsonl")
	first := `{"type":"user/message","data":{"id":"u","content":[{"type":"text","text":"原始内容"}]}}` + "\n"
	second := `{"type":"user/message","data":{"id":"u","content":[{"type":"text","text":"新版内容"}]}}` + "\n"
	if err := os.WriteFile(firstPath, []byte(first), 0600); err != nil {
		t.Fatal(err)
	}
	service := New()
	item, err := service.summary(context.Background(), "dsh", root, firstPath)
	if err != nil {
		t.Fatal(err)
	}
	service.sessions[item.Key] = item
	before, err := service.Page(context.Background(), item.Key, "", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondPath, []byte(second), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := service.Page(context.Background(), item.Key, "", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	if before.Revision == after.Revision || messageText(after.Messages[0]) != "新版内容" {
		t.Fatalf("未跟随最新代数: %#v", after)
	}
	updated, err := service.summary(context.Background(), "dsh", root, secondPath)
	if err != nil || updated.Key != item.Key {
		t.Fatalf("代数切换改变了会话标识: %#v %v", updated, err)
	}
}
