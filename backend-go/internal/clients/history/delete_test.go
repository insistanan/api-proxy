package history

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fileSession(t *testing.T, agent string) (*Service, Session) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "session.jsonl")
	if err := os.WriteFile(path, []byte("{\"type\":\"session\",\"id\":\"session\"}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	service := New()
	item := Session{Key: "key", ID: "session", Agent: agent, Source: path, root: root}
	service.sessions[item.Key] = item
	return service, item
}

func TestDelete_PreviewsMovesSidecarsAndCanUndo(t *testing.T) {
	service, item := fileSession(t, "claude")
	sidecar := filepath.Join(item.root, "session")
	if err := os.Mkdir(sidecar, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sidecar, "attachment.txt"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(item.root, "other.jsonl")
	if err := os.WriteFile(other, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	preview, err := service.PreviewDelete(context.Background(), item.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Targets) != 2 {
		t.Fatalf("未预览会话与附件: %+v", preview)
	}
	result, err := service.Delete(context.Background(), item.Key, preview.Token)
	if err != nil || !result.Committed || result.Undo == "" {
		t.Fatalf("安全删除失败: %+v %v", result, err)
	}
	if _, err := os.Stat(item.Source); !os.IsNotExist(err) {
		t.Fatalf("原会话未移走: %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("不相关会话被改变: %v", err)
	}
	if _, err := service.UndoDelete(context.Background(), result.Undo); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(sidecar, "attachment.txt")); err != nil || string(raw) != "keep" {
		t.Fatalf("专属附件未恢复: %q %v", raw, err)
	}
}

func TestDelete_RejectsChangedFileAndCannotReplayToken(t *testing.T) {
	service, item := fileSession(t, "pi")
	preview, err := service.PreviewDelete(context.Background(), item.Key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(item.Source, []byte("new content"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Delete(context.Background(), item.Key, preview.Token); err == nil {
		t.Fatal("确认期间变更的文件不应删除")
	}
	if _, err := service.Delete(context.Background(), item.Key, preview.Token); err == nil {
		t.Fatal("删除确认不能重放")
	}
	if _, err := os.Stat(item.Source); err != nil {
		t.Fatal(err)
	}
}

func TestUndoDelete_RefusesToOverwriteRecreatedSession(t *testing.T) {
	service, item := fileSession(t, "pi")
	preview, err := service.PreviewDelete(context.Background(), item.Key)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Delete(context.Background(), item.Key, preview.Token)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(item.Source, []byte("new native session"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UndoDelete(context.Background(), result.Undo); err == nil {
		t.Fatal("恢复不能覆盖原生端新建的记录")
	}
}

func TestDeleteOpenCode_BackupTransactionAndRestorePreserveOtherSessions(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "opencode.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		`CREATE TABLE session (id TEXT PRIMARY KEY, parent_id TEXT, title TEXT)`,
		`CREATE TABLE message (id TEXT PRIMARY KEY, session_id TEXT REFERENCES session(id), data TEXT)`,
		`CREATE TABLE part (id TEXT PRIMARY KEY, session_id TEXT REFERENCES session(id), message_id TEXT REFERENCES message(id), data BLOB)`,
		`INSERT INTO session VALUES ('target',NULL,'目标'),('other',NULL,'保留')`,
		`INSERT INTO message VALUES ('m','target','message'),('other-m','other','keep')`,
		`INSERT INTO part VALUES ('p','target','m',x'0001ff')`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	service := New()
	service.sessions["key"] = Session{Key: "key", ID: "target", Agent: "opencode", Source: path, root: root, schema: "session"}
	preview, err := service.PreviewDelete(context.Background(), "key")
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Delete(context.Background(), "key", preview.Token)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM session`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("删除影响其他会话: %d %v", count, err)
	}
	if _, err := service.UndoDelete(context.Background(), result.Undo); err != nil {
		t.Fatal(err)
	}
	var raw []byte
	if err := db.QueryRow(`SELECT data FROM part WHERE id='p'`).Scan(&raw); err != nil || len(raw) != 3 || raw[2] != 255 {
		t.Fatalf("BLOB 未完整恢复: %v %v", raw, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM message`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("恢复丢失消息: %d %v", count, err)
	}
}

func TestMoveExclusive_RefusesExistingTarget(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "from"), filepath.Join(root, "to")
	for path, text := range map[string]string{from: "original", to: "native session"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := moveExclusive(from, to); err == nil {
		t.Fatal("已有目标必须被系统原子保护")
	}
	for path, text := range map[string]string{from: "original", to: "native session"} {
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != text {
			t.Fatalf("移动覆盖了已有文件: %s %q %v", path, raw, err)
		}
	}
}

func TestUndoDelete_RejectsModifiedBackup(t *testing.T) {
	service, item := fileSession(t, "pi")
	preview, err := service.PreviewDelete(context.Background(), item.Key)
	if err != nil {
		t.Fatal(err)
	}
	result, err := service.Delete(context.Background(), item.Key, preview.Token)
	if err != nil {
		t.Fatal(err)
	}
	path := service.undo[result.Undo].Paths[0].To
	if err := os.WriteFile(path, []byte("externally modified backup"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := service.UndoDelete(context.Background(), result.Undo); err == nil || !strings.Contains(err.Error(), "备份文件已被外部修改") {
		t.Fatalf("不应恢复被外部修改的备份: %v", err)
	}
	if _, err := os.Stat(item.Source); !os.IsNotExist(err) {
		t.Fatalf("拒绝恢复时原位置应保持空缺: %v", err)
	}
}

func TestDelete_CodexCompressedSiblingsMoveTogether(t *testing.T) {
	service, item := fileSession(t, "codex")
	for _, suffix := range []string{".zst", ".zstd"} {
		if err := os.WriteFile(item.Source+suffix, []byte("compressed copy"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	preview, err := service.PreviewDelete(context.Background(), item.Key)
	if err != nil || len(preview.Targets) != 3 {
		t.Fatalf("未包含全部同名副本: %+v %v", preview, err)
	}
	result, err := service.Delete(context.Background(), item.Key, preview.Token)
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"", ".zst", ".zstd"} {
		if _, err := os.Stat(item.Source + suffix); !os.IsNotExist(err) {
			t.Fatalf("原位置仍有副本: %s %v", suffix, err)
		}
	}
	if _, err := service.UndoDelete(context.Background(), result.Undo); err != nil {
		t.Fatal(err)
	}
}

func TestDelete_DSHMovesAllGenerationsAndAttachments(t *testing.T) {
	service := New()
	root := t.TempDir()
	dir := filepath.Join(root, "project", "session-id")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"session.v0.jsonl", "session.v1.jsonl", "attachment.png"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	item := Session{Key: "key", ID: "session-id", Agent: "dsh", Source: filepath.Join(dir, "session.v1.jsonl"), root: root}
	service.sessions[item.Key] = item
	preview, err := service.PreviewDelete(context.Background(), item.Key)
	if err != nil || len(preview.Targets) != 1 || preview.Targets[0] != dir {
		t.Fatalf("未限定完整的单会话目录: %+v %v", preview, err)
	}
	result, err := service.Delete(context.Background(), item.Key, preview.Token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("目录未移走: %v", err)
	}
	if _, err := service.UndoDelete(context.Background(), result.Undo); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "session.v0.jsonl")); err != nil || string(raw) != "session.v0.jsonl" {
		t.Fatalf("旧代记录未恢复: %q %v", raw, err)
	}
}

func TestDeleteOpenCode_RejectsChildSessionsTriggersAndUnbackedDependencies(t *testing.T) {
	for _, test := range []struct {
		name, setup, message string
	}{
		{"child", `INSERT INTO session VALUES ('child','target')`, "子会话"},
		{"trigger", `CREATE TRIGGER native_delete AFTER DELETE ON session BEGIN DELETE FROM audit; END`, "触发器"},
		{"dependency", `CREATE TABLE unknown (owner TEXT REFERENCES session(id) ON DELETE CASCADE)`, "依赖"},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "opencode.db")
			db, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, statement := range []string{
				`CREATE TABLE session (id TEXT PRIMARY KEY, parent_id TEXT)`,
				`CREATE TABLE audit (data TEXT)`,
				`INSERT INTO session VALUES ('target',NULL)`, test.setup,
			} {
				if _, err := db.Exec(statement); err != nil {
					t.Fatal(err)
				}
			}
			service := New()
			service.sessions["key"] = Session{Key: "key", ID: "target", Agent: "opencode", Source: path, root: root, schema: "session"}
			if _, err := service.PreviewDelete(context.Background(), "key"); err == nil || !strings.Contains(err.Error(), test.message) {
				t.Fatalf("未拒绝不安全关系: %v", err)
			}
		})
	}
}
