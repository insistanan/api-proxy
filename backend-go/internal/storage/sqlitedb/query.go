package sqlitedb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
)

// BoolToInt 将布尔值转换为 SQLite 整型标记（0 或 1）。
func BoolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// InPlaceholders 返回 n 个逗号分隔的 SQL 占位符（n <= 0 时返回空串）。
func InPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.Repeat("?,", n-1) + "?"
}

// InClause 返回 IN 子句占位符与对应的参数列表，避免各处重复转换字符串切片。
func InClause(values []string) (string, []any) {
	args := make([]any, len(values))
	for i, value := range values {
		args[i] = value
	}
	return InPlaceholders(len(values)), args
}

type Scanner = interface{ Scan(...any) error }

type ListReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// QueryList 保留非 nil 的空列表，并分别返回扫描或迭代错误。
func QueryList[T any](ctx context.Context, db ListReader, scan func(Scanner, *T) error, query string, args ...any) ([]T, error) {
	return QueryValues(ctx, db, func(row Scanner) (T, error) {
		var item T
		err := scan(row, &item)
		return item, err
	}, query, args...)
}

func QueryValues[T any](ctx context.Context, db ListReader, scan func(Scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return CollectValues(rows, []T{}, scan)
}

// CollectRows 消费并关闭游标，保留传入空列表的形态。
func CollectRows[T any](rows *sql.Rows, items []T, scan func(Scanner, *T) error) ([]T, error) {
	return CollectValues(rows, items, func(row Scanner) (T, error) {
		var item T
		err := scan(row, &item)
		return item, err
	})
}

// CollectValues uses the same decoder for query rows and single records.
func CollectValues[T any](rows *sql.Rows, items []T, scan func(Scanner) (T, error)) ([]T, error) {
	err := VisitRows(rows, func(row Scanner) error {
		item, err := scan(row)
		if err != nil {
			items = nil
			return err
		}
		items = append(items, item)
		return nil
	})
	return items, err
}

// CollectColumn 将单列查询结果读入列表，沿用调用方的空列表约定。
func CollectColumn[T any](rows *sql.Rows, items []T) ([]T, error) {
	return CollectRows(rows, items, func(row Scanner, item *T) error { return row.Scan(item) })
}

// ScanJSON accepts both SQLite TEXT and BLOB without borrowing the driver's buffer.
func ScanJSON(row Scanner, value *json.RawMessage) error {
	return row.Scan((*[]byte)(value))
}

// VisitRows closes the cursor on both scan and iteration errors. The visitor
// may update an aggregate directly without building an intermediate slice.
func VisitRows(rows *sql.Rows, visit func(Scanner) error) (err error) {
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
