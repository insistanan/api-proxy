package history

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestReadOpenCode_V2CombinesSplitAndInlineParts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	statements := []string{
		`CREATE TABLE session_message (id TEXT, session_id TEXT, type TEXT, time_created INTEGER, seq INTEGER, data TEXT)`,
		`CREATE TABLE session_part (message_id TEXT, session_id TEXT, ordinal INTEGER, type TEXT, data TEXT)`,
		`INSERT INTO session_message VALUES ('u','s','user',1000,1,'{"text":"问题"}')`,
		`INSERT INTO session_message VALUES ('a','s','assistant',2000,2,'{"content":[{"type":"text","text":"后续内容"}]}')`,
		`INSERT INTO session_part VALUES ('a','s',0,'text','{"text":"拆分内容"}')`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	messages, err := readOpenCode(context.Background(), Session{ID: "s", Source: path, schema: "session_v2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || messages[0].Role != "user" || messageText(messages[1]) != "拆分内容\n后续内容" {
		t.Fatalf("V2 拆分字段或排序不正确: %#v", messages)
	}
}

func TestReadOpenCode_V1ReadsToolsAndRealUsage(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	statements := []string{
		`CREATE TABLE message (id TEXT, session_id TEXT, time_created INTEGER, data TEXT)`,
		`CREATE TABLE part (id TEXT, message_id TEXT, session_id TEXT, time_created INTEGER, data TEXT)`,
		`INSERT INTO message VALUES ('a','s',1000,'{"role":"assistant","tokens":{"input":7},"modelID":"recorded-model"}')`,
		`INSERT INTO part VALUES ('p','a','s',1000,'{"type":"tool","tool":"read","callID":"call","state":{"input":{"path":"a"},"output":"结果","status":"completed"}}')`,
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	messages, err := readOpenCode(context.Background(), Session{ID: "s", Source: path, schema: "session"})
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 1 || len(messages[0].Blocks) != 2 || messages[0].Blocks[1].Text != "结果" || messages[0].Usage["input"] != 7 {
		t.Fatalf("V1 工具结果或用量丢失: %#v", messages)
	}
	if _, exists := messages[0].Usage["output"]; exists {
		t.Fatal("不应补造未记录的输出用量")
	}
}

func TestPage_OpenCodeLegacyRefreshesWhenOnlyMessageChanges(t *testing.T) {
	root := t.TempDir()
	messageDir := filepath.Join(root, "message", "s")
	if err := os.MkdirAll(messageDir, 0700); err != nil {
		t.Fatal(err)
	}
	sessionPath := filepath.Join(root, "session.json")
	messagePath := filepath.Join(messageDir, "u.json")
	if err := os.WriteFile(sessionPath, []byte(`{"id":"s"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(messagePath, []byte(`{"id":"u","role":"user","text":"旧内容"}`), 0600); err != nil {
		t.Fatal(err)
	}
	service := New()
	service.sessions["key"] = Session{Key: "key", ID: "s", Agent: "opencode", Source: sessionPath, root: root, schema: "legacy"}
	before, err := service.Page(context.Background(), "key", "", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(messagePath, []byte(`{"id":"u","role":"user","text":"新内容"}`), 0600); err != nil {
		t.Fatal(err)
	}
	after, err := service.Page(context.Background(), "key", "", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	if before.Revision == after.Revision || messageText(after.Messages[0]) != "新内容" {
		t.Fatalf("旧版消息缓存未刷新: %#v", after)
	}
}
