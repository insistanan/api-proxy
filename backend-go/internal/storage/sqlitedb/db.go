// Package sqlitedb 统一业务库的连接预算；连接由装配层或独立存储的创建者关闭。
package sqlitedb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

func Open(path string) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("数据库路径不能为空")
	}
	dsn := path
	if path != ":memory:" {
		uri, err := fileURI(path)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return nil, fmt.Errorf("创建数据库目录失败: %w", err)
		}
		dsn = uri
	}
	db, err := sql.Open("sqlite", dsn+"?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=cache_size(-512)&_pragma=temp_store(MEMORY)")
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

// OpenInitialized transfers ownership only after the store is initialized.
func OpenInitialized[T any](path string, initialize func(*sql.DB) (T, error)) (T, error) {
	var zero T
	db, err := Open(path)
	if err != nil {
		return zero, err
	}
	store, err := initialize(db)
	if err != nil {
		return zero, errors.Join(err, db.Close())
	}
	return store, nil
}

// OpenWithReadPool 完成建表与迁移后才打开只读池；初始化失败时关闭写连接，不留下半成品。
func OpenWithReadPool(path string, initialize func(*sql.DB) error) (*sql.DB, *sql.DB, error) {
	writer, err := Open(path)
	if err != nil {
		return nil, nil, err
	}
	if err := initialize(writer); err != nil {
		return nil, nil, errors.Join(err, writer.Close())
	}
	reader, err := OpenReadPool(path, writer)
	if err != nil {
		return nil, nil, errors.Join(err, writer.Close())
	}
	return writer, reader, nil
}

type schemaWriter interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

// EnsureColumn uses a repo-defined declaration and returns whether the column already existed.
func EnsureColumn(ctx context.Context, db schemaWriter, table, name, declaration string) (bool, error) {
	var exists bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)", table, name).Scan(&exists); err != nil {
		return false, fmt.Errorf("读取 %s 表结构失败: %w", table, err)
	}
	if exists {
		return true, nil
	}
	quote := func(name string) string { return "\"" + strings.ReplaceAll(name, "\"", "\"\"") + "\"" }
	_, err := db.ExecContext(ctx, "ALTER TABLE "+quote(table)+" ADD COLUMN "+quote(name)+" "+declaration)
	return false, err
}

// Rollback 供 defer 使用：提交后返回的 sql.ErrTxDone 属正常结束，其余回滚失败记录日志。
func Rollback(tx *sql.Tx, scope string) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		log.Printf("[%s-Rollback] 事务回滚失败: %v", scope, err)
	}
}

// WithWriteTx 发布完整写事务。回调失败后由 Rollback 释放事务。
func WithWriteTx(ctx context.Context, db *sql.DB, scope string, write func(*sql.Tx) error) error {
	_, err := TxResult(ctx, db, nil, scope, func(tx *sql.Tx) (struct{}, error) {
		return struct{}{}, write(tx)
	})
	return err
}

// InitializeV1 指定版本与建表、写入初始数据在同一事务内提交。
func InitializeV1(ctx context.Context, db *sql.DB, scope, label string, create func(*sql.Tx) error) error {
	return WithWriteTx(ctx, db, scope, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		switch version {
		case 1:
			return nil
		case 0:
			if err := create(tx); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "PRAGMA user_version = 1")
			return err
		default:
			return fmt.Errorf("不支持的%s版本: %d", label, version)
		}
	})
}

// TxResult commits only when the callback succeeds, preserving its result if commit fails.
func TxResult[T any](ctx context.Context, db *sql.DB, opts *sql.TxOptions, scope string, run func(*sql.Tx) (T, error)) (T, error) {
	var zero T
	return txResult(ctx, db, opts, scope, zero, run)
}

// ReadSnapshot groups related reads on one snapshot and preserves the caller's initial result if opening fails.
func ReadSnapshot[T any](ctx context.Context, db *sql.DB, scope string, initial T, read func(*sql.Tx) (T, error)) (T, error) {
	return txResult(ctx, db, &sql.TxOptions{ReadOnly: true}, scope, initial, read)
}

func txResult[T any](ctx context.Context, db *sql.DB, opts *sql.TxOptions, scope string, initial T, run func(*sql.Tx) (T, error)) (T, error) {
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return initial, err
	}
	defer Rollback(tx, scope)
	result, err := run(tx)
	if err != nil {
		return result, err
	}
	return result, tx.Commit()
}
