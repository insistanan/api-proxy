package history

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQuery_CountsAllMatchesBeforePagination(t *testing.T) {
	service := New()
	for _, agent := range []string{"claude", "codex", "opencode", "pi", "dsh"} {
		service.scannedAt[agent] = time.Now()
		service.snapshots[agent] = Listing{Sessions: []Session{}, Sources: []SourceStatus{}}
	}
	for index := 0; index < 1118; index++ {
		item := Session{Key: fmt.Sprint(index), ID: fmt.Sprint(index), Agent: "codex", Title: "matching task", Project: "project", Updated: int64(index)}
		snapshot := service.snapshots["codex"]
		snapshot.Sessions = append(snapshot.Sessions, item)
		service.snapshots["codex"] = snapshot
	}
	service.snapshots["claude"] = Listing{Sessions: []Session{{Key: "claude", Agent: "claude", Title: "matching task", Project: "other"}}}
	page, err := service.Query(context.Background(), "", "matching", "", 50, 50, false)
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1119 || page.Counts["codex"] != 1118 || page.Counts["claude"] != 1 || page.Projects["project"] != 1118 || len(page.Sessions) != 50 || page.Sessions[0].ID != "1067" {
		t.Fatalf("总数、角标或分页顺序错误: %+v", page)
	}
	last, err := service.Query(context.Background(), "codex", "matching", "project", 1100, 50, false)
	if err != nil || len(last.Sessions) != 18 || last.Total != 1118 {
		t.Fatalf("最后一页丢失: %+v %v", last, err)
	}
}

func TestSearch_LocatesEachUnicodeOccurrenceAndContentBlock(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	text := "你好🌳" + strings.Repeat("x", 4500) + "Do not stop and do NOT stop"
	raw := `{"type":"user","uuid":"u","message":{"content":[{"type":"text","text":"other"},{"type":"text","text":"` + text + `"}]}}` + "\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	service := New()
	service.sessions["key"] = Session{Key: "key", Agent: "claude", Source: path, root: root}
	matches, truncated, revision, err := service.Search(context.Background(), "key", "do not stop")
	if err != nil {
		t.Fatal(err)
	}
	if truncated || revision == "" || len(matches) != 2 || matches[0].Block != 1 || matches[0].Offset != 4503 || matches[1].Offset != 4519 {
		t.Fatalf("未返回每处命中的字符位置: %+v %v", matches, truncated)
	}
	part, _, err := service.Content(context.Background(), "key", revision, 0, matches[0].Block, matches[0].Offset, matches[0].Length)
	if err != nil || part != "Do not stop" {
		t.Fatalf("搜索位置与正文接口不一致: %q %v", part, err)
	}
	page, err := service.Page(context.Background(), "key", "", 0, 60)
	if err != nil || len(page.Turns) != 1 {
		t.Fatalf("用户消息应出现在目录中: %+v %v", page.Turns, err)
	}
}
