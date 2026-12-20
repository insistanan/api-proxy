package agentflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// 已有文件先只读检查，不能先用业务连接设置 WAL 或尝试补表。
func preflightFile(ctx context.Context, path string) (err error) {
	if path == ":memory:" {
		return nil
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("智能体编排运行库必须是普通文件")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	name := filepath.ToSlash(absolute)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	u := url.URL{Scheme: "file", Path: name, RawQuery: "mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(5000)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	return inspectRuntime(ctx, db)
}

type schemaObject struct {
	kind, name, definition string
}

func schemaObjects(ctx context.Context, tx *sql.Tx) ([]schemaObject, error) {
	return sqlitedb.QueryValues(ctx, tx, func(row sqlitedb.Scanner) (schemaObject, error) {
		var obj schemaObject
		err := row.Scan(&obj.kind, &obj.name, &obj.definition)
		return obj, err
	}, `SELECT type,name,sql FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*' ORDER BY type,name`)
}

// 从同一版建表代码取得参照，避免另抄一套字段和部分唯一索引。未知结构不自动修补。
func currentSchema(ctx context.Context) (_ []schemaObject, err error) {
	db, err := sqlitedb.Open(":memory:")
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	if err := initialize(ctx, db); err != nil {
		return nil, err
	}
	return sqlitedb.ReadSnapshot(ctx, db, "AgentFlow-Schema", []schemaObject(nil), func(tx *sql.Tx) ([]schemaObject, error) {
		return schemaObjects(ctx, tx)
	})
}

func inspectRuntime(ctx context.Context, db *sql.DB) error {
	_, err := sqlitedb.ReadSnapshot(ctx, db, "AgentFlow-Preflight", struct{}{}, func(tx *sql.Tx) (struct{}, error) {
		return struct{}{}, inspectSchema(ctx, tx)
	})
	return err
}

func inspectSchema(ctx context.Context, tx *sql.Tx) error {
	var version int
	if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	objects, err := schemaObjects(ctx, tx)
	if err != nil {
		return err
	}
	if version == 0 && len(objects) == 0 {
		return nil
	}
	if version != 1 {
		return fmt.Errorf("智能体编排基础库版本 %d 与现有结构不匹配，已停止初始化", version)
	}
	exists, err := runtimeTableExists(ctx, tx)
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("已有编排数据缺少运行库版本，请先备份并核对迁移来源")
	}
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT count(*),coalesce(min(version),0) FROM flow_runtime`).Scan(&count, &version); err != nil {
		return err
	}
	if count != 1 {
		return errors.New("智能体编排运行库需要唯一的版本记录，已停止初始化")
	}
	if version != RuntimeVersion {
		return fmt.Errorf("智能体编排运行库版本为 %d，当前需要 %d，请停止旧调度并备份后迁移", version, RuntimeVersion)
	}
	want, err := currentSchema(ctx)
	if err != nil {
		return err
	}
	if !slices.Equal(objects, want) {
		return errors.New("智能体编排运行库结构与版本不符，请保留原库并核对备份")
	}
	return nil
}
