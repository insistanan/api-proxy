// Package insights 保存网关对话素材、复盘与群聊数据，不依赖 HTTP 接入层。
package insights

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Store struct {
	db *sql.DB
}

// ExtractCursor 与日志索引的 (started_at, request_id) 顺序一致，时间单位为 Unix 毫秒。
type ExtractCursor struct {
	StartedAt int64  `json:"startedAt"`
	RequestID string `json:"requestId"`
}

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sqlitedb.Open(path)
	if err != nil {
		return nil, fmt.Errorf("打开对话素材库失败: %w", err)
	}
	if err := initialize(ctx, db); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func requireAffectedRow(result sql.Result, err, unchanged error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return unchanged
	}
	return nil
}

func initialize(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始素材库迁移失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Insights")
	if err := ensureTable(ctx, tx, tables[0]); err != nil {
		return err
	}
	var rawVersion string
	err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&rawVersion)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("读取素材库版本失败: %w", err)
	}
	version := 0
	if err == nil {
		var parseErr error
		version, parseErr = strconv.Atoi(rawVersion)
		if parseErr != nil {
			return fmt.Errorf("素材库版本无效 %q: %w", rawVersion, parseErr)
		}
		if version < 0 || version > schemaVersion {
			return fmt.Errorf("不支持的素材库版本: %d（当前支持 %d）", version, schemaVersion)
		}
	}
	for _, table := range tables[1:] {
		if err := ensureTable(ctx, tx, table); err != nil {
			return err
		}
	}
	for _, statement := range indexes {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("创建素材库索引失败: %w", err)
		}
	}
	if version == 0 {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES ('extract_cursor', '{"startedAt":0,"requestId":""}') ON CONFLICT(key) DO NOTHING`); err != nil {
			return fmt.Errorf("初始化抽取游标失败: %w", err)
		}
	}
	if _, err := readExtractCursor(ctx, tx); err != nil {
		return err
	}
	if err := writeMeta(ctx, tx, "schema_version", strconv.Itoa(schemaVersion)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交素材库迁移失败: %w", err)
	}
	return nil
}

func ensureTable(ctx context.Context, tx *sql.Tx, table tableSchema) error {
	definitions := append([]string(nil), table.columns...)
	if len(table.primaryKey) > 0 {
		definitions = append(definitions, "PRIMARY KEY ("+strings.Join(table.primaryKey, ", ")+")")
	}
	if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+table.name+` (`+strings.Join(definitions, ", ")+`)`); err != nil {
		return fmt.Errorf("创建素材表 %s 失败: %w", table.name, err)
	}
	columns, err := tableColumns(ctx, tx, table.name)
	if err != nil {
		return err
	}
	keys := table.primaryKey
	if len(keys) == 0 {
		keys = []string{"id"}
	}
	for i, key := range keys {
		if columns[key] != i+1 {
			return fmt.Errorf("素材表 %s 的主键 %s 缺失或顺序不匹配", table.name, key)
		}
	}
	for _, definition := range table.columns {
		name := strings.Fields(definition)[0]
		if _, exists := columns[name]; exists {
			continue
		}
		// 标识符全部来自本文件的静态表定义，不接受外部输入。
		if _, err := tx.ExecContext(ctx, `ALTER TABLE `+table.name+` ADD COLUMN `+definition); err != nil {
			return fmt.Errorf("素材表 %s 补列 %s 失败: %w", table.name, name, err)
		}
	}
	return nil
}

func tableColumns(ctx context.Context, tx *sql.Tx, table string) (map[string]int, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, pk FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, fmt.Errorf("读取素材表 %s 结构失败: %w", table, err)
	}
	defer rows.Close()
	columns := make(map[string]int)
	for rows.Next() {
		var name string
		var keyOrder int
		if err := rows.Scan(&name, &keyOrder); err != nil {
			return nil, fmt.Errorf("读取素材表 %s 列失败: %w", table, err)
		}
		columns[name] = keyOrder
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历素材表 %s 列失败: %w", table, err)
	}
	return columns, rows.Close()
}

// ExtractCursor 读取持久化位置；损坏或丢失时返回错误，不能从头重放素材。
func (s *Store) ExtractCursor(ctx context.Context) (ExtractCursor, error) {
	return readExtractCursor(ctx, s.db)
}

func readExtractCursor(ctx context.Context, source interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (ExtractCursor, error) {
	var raw string
	if err := source.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'extract_cursor'`).Scan(&raw); err != nil {
		return ExtractCursor{}, fmt.Errorf("读取抽取游标失败: %w", err)
	}
	// 指针区分显式零值与缺失字段，避免把损坏的游标当成初始位置。
	var fields struct {
		StartedAt *int64  `json:"startedAt"`
		RequestID *string `json:"requestId"`
	}
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return ExtractCursor{}, fmt.Errorf("解析抽取游标失败: %w", err)
	}
	if fields.StartedAt == nil || fields.RequestID == nil {
		return ExtractCursor{}, fmt.Errorf("抽取游标缺少 startedAt 或 requestId")
	}
	cursor := ExtractCursor{StartedAt: *fields.StartedAt, RequestID: *fields.RequestID}
	return cursor, validateExtractCursor(cursor)
}

func validateExtractCursor(cursor ExtractCursor) error {
	if cursor.StartedAt < 0 || (cursor.StartedAt != 0 && strings.TrimSpace(cursor.RequestID) == "") {
		return fmt.Errorf("抽取游标无效: startedAt=%d, requestId=%q", cursor.StartedAt, cursor.RequestID)
	}
	return nil
}

// saveExtractCursor 在抽取批次的同一事务中写入，不能先于素材独立提交。
func saveExtractCursor(ctx context.Context, tx *sql.Tx, cursor ExtractCursor) error {
	if err := validateExtractCursor(cursor); err != nil {
		return err
	}
	raw, err := json.Marshal(cursor)
	if err != nil {
		return fmt.Errorf("编码抽取游标失败: %w", err)
	}
	return writeMeta(ctx, tx, "extract_cursor", string(raw))
}

func writeMeta(ctx context.Context, tx *sql.Tx, key, value string) error {
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
		return fmt.Errorf("写入素材库元数据 %s 失败: %w", key, err)
	}
	return nil
}

// readMeta 读取素材元数据；键不存在时返回空串。
func readMeta(ctx context.Context, tx *sql.Tx, key string) (string, error) {
	var value string
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key=?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return value, err
}
