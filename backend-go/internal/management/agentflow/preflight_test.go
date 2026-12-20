package agentflow

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func TestRuntimePreflightRejectsUnexpectedSchemaWithoutRepair(t *testing.T) {
	for name, alter := range map[string]string{
		"旧版本":       `UPDATE flow_runtime SET version=2`,
		"多版本":       `INSERT INTO flow_runtime VALUES(99)`,
		"无版本":       `DELETE FROM flow_runtime`,
		"缺少版本表":     `DROP TABLE flow_runtime`,
		"基础版本错误":    `PRAGMA user_version=0`,
		"缺少占用索引":    `DROP INDEX flow_turns_occupied_session`,
		"缺少登记编号":    `ALTER TABLE flow_registrations RENAME COLUMN request_id TO old_request`,
		"缺少删除记录触发器": `DROP TRIGGER remember_run_delete`,
		"残留旧表":      `CREATE TABLE flow_joins(id TEXT PRIMARY KEY)`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "临时 编排.db")
			s, err := Open(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			_, err = s.db.ExecContext(ctx, alter)
			if err := errors.Join(err, s.Close()); err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if reopened, err := Open(ctx, path); err == nil {
				reopened.Close()
				t.Fatal("不匹配的运行库被打开")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("拒绝打开时改写了原库，%v", err)
			}
		})
	}
}

func TestRuntimeInitializationIsAtomic(t *testing.T) {
	ctx := t.Context()
	db, err := sqlitedb.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// 刻意在最后一个运行表触发建表失败，基础表也必须回滚。
	if _, err := db.ExecContext(ctx, `CREATE TABLE flow_feedback(existing TEXT)`); err != nil {
		t.Fatal(err)
	}
	if err := initialize(ctx, db); err == nil {
		t.Fatal("运行表冲突时初始化仍成功")
	}
	var count, version int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if count != 1 || version != 0 {
		t.Fatalf("初始化部分提交，对象数 %d，基础版本 %d", count, version)
	}
}
