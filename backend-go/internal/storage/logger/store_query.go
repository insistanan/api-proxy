// 日志查询：CLI 时段查询、分页运行日志与入库规范化。

package logger

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func (s *Store) QueryAppLogs(ctx context.Context, opts QueryOptions) ([]AppLog, error) {
	if s == nil {
		return nil, nil
	}
	query := `SELECT id, unix_milli, timestamp, tag, message FROM app_logs WHERE unix_milli >= ? AND unix_milli <= ?`
	args := []any{opts.From, opts.To}
	query += ` ORDER BY unix_milli ASC, id ASC`
	if opts.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, opts.Limit)
	}
	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询 app_logs 失败: %w", err)
	}
	return sqlitedb.CollectRows(rows, make([]AppLog, 0), func(row sqlitedb.Scanner, entry *AppLog) error {
		return row.Scan(&entry.ID, &entry.UnixMilli, &entry.Timestamp, &entry.Tag, &entry.Message)
	})
}

func (s *Store) QueryTrafficLogs(ctx context.Context, opts QueryOptions) ([]TrafficLog, error) {
	if s == nil {
		return nil, nil
	}
	query := s.trafficSelect() + ` WHERE t.unix_milli >= ? AND t.unix_milli <= ?`
	args := []any{opts.From, opts.To}
	if opts.RequestID != "" {
		query += ` AND t.request_id = ?`
		args = append(args, opts.RequestID)
	}
	query += ` ORDER BY t.unix_milli ASC, t.id ASC`
	if opts.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, opts.Limit)
	}
	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询 traffic_logs 失败: %w", err)
	}
	return sqlitedb.CollectValues(rows, []TrafficLog{}, func(row sqlitedb.Scanner) (TrafficLog, error) {
		return s.scanTrafficRow(row)
	})
}

func (s *Store) QueryRequestLogs(ctx context.Context, opts QueryOptions) ([]json.RawMessage, error) {
	return s.queryRequestLogs(ctx, opts, 0)
}

func (s *Store) queryRequestLogs(ctx context.Context, opts QueryOptions, maxBytes int) ([]json.RawMessage, error) {
	if s == nil {
		return nil, nil
	}
	query := `SELECT payload_json FROM request_logs WHERE 1=1`
	args := make([]any, 0, 6)
	if opts.From > 0 {
		query += ` AND unix_milli >= ?`
		args = append(args, opts.From)
	}
	if opts.To > 0 {
		query += ` AND unix_milli <= ?`
		args = append(args, opts.To)
	}
	if opts.RequestID != "" {
		query += ` AND request_id = ?`
		args = append(args, opts.RequestID)
	}
	if opts.APIType != "" {
		query += ` AND api_type = ?`
		args = append(args, opts.APIType)
	}
	order := ` ORDER BY unix_milli DESC, id DESC`
	if opts.Ascending {
		order = ` ORDER BY unix_milli ASC, id ASC`
	}
	query += order
	if opts.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, opts.Limit)
	}
	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("查询 request_logs 失败: %w", err)
	}
	bytes := 0
	return sqlitedb.CollectRows(rows, []json.RawMessage{}, func(row sqlitedb.Scanner, entry *json.RawMessage) error {
		var payload []byte
		if err := row.Scan(&payload); err != nil {
			return err
		}
		bytes += len(payload)
		if maxBytes > 0 && bytes > maxBytes {
			return ErrLogDetailTooLarge
		}
		*entry = payload
		return nil
	})
}

func normalizeTrafficLog(entry TrafficLog) TrafficLog {
	entry.URL = upstreamreq.RedactURL(entry.URL)
	now := time.Now()
	if entry.UnixMilli == 0 {
		entry.UnixMilli = now.UnixMilli()
	} else {
		now = time.UnixMilli(entry.UnixMilli)
	}
	if entry.Timestamp == "" {
		entry.Timestamp = now.UTC().Format(time.RFC3339Nano)
	}
	if entry.Body != "" && !entry.bodyPrepared {
		prepared, originalBytes, truncated := logbody.PrepareBody([]byte(entry.Body))
		entry.Body = prepared
		if entry.OriginalBytes == 0 {
			entry.OriginalBytes = originalBytes
		}
		entry.Truncated = entry.Truncated || truncated
	}
	return entry
}

func normalizeRequestRecord(entry RequestLogRecord) RequestLogRecord {
	now := time.Now()
	if entry.UnixMilli == 0 {
		if parsed, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
			entry.UnixMilli = parsed.UnixMilli()
			now = parsed
		} else {
			entry.UnixMilli = now.UnixMilli()
		}
	}
	if entry.Timestamp == "" {
		entry.Timestamp = now.UTC().Format(time.RFC3339Nano)
	}
	if entry.APIType == "" {
		entry.APIType = "unknown"
	}
	if len(entry.Payload) == 0 {
		entry.Payload = []byte("{}")
	}
	return entry
}

type RuntimeLogOptions struct {
	Search string
	Before string
	Limit  int
}

type RuntimeLogPage struct {
	Logs       []AppLog `json:"logs"`
	NextCursor string   `json:"nextCursor,omitempty"`
}

func (s *Store) ListRuntimeLogs(ctx context.Context, opts RuntimeLogOptions) (RuntimeLogPage, error) {
	page := RuntimeLogPage{Logs: []AppLog{}}
	if s == nil {
		return page, fmt.Errorf("日志存储不可用")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 100)
	query := `SELECT id, unix_milli, timestamp, tag, message FROM app_logs WHERE 1 = 1`
	args := []any{}
	if search := strings.TrimSpace(opts.Search); search != "" {
		query += ` AND instr(lower(tag || ' ' || message), lower(?)) > 0`
		args = append(args, search)
	}
	if opts.Before != "" {
		cursor, err := decodeLogCursor(opts.Before)
		if err != nil {
			return page, err
		}
		id, err := strconv.ParseInt(cursor.Key, 10, 64)
		if err != nil || id <= 0 {
			return page, ErrInvalidLogCursor
		}
		query += ` AND (unix_milli < ? OR (unix_milli = ? AND id < ?))`
		args = append(args, cursor.Time, cursor.Time, id)
	}
	query += ` ORDER BY unix_milli DESC, id DESC LIMIT ?`
	args = append(args, limit+1)
	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return page, fmt.Errorf("查询运行日志失败: %w", err)
	}
	defer rows.Close()
	pageBytes := 0
	hasMore := false
	for rows.Next() {
		var entry AppLog
		if err := rows.Scan(&entry.ID, &entry.UnixMilli, &entry.Timestamp, &entry.Tag, &entry.Message); err != nil {
			return page, err
		}
		entryBytes := len(entry.Message) + len(entry.Tag) + len(entry.Timestamp)
		if len(page.Logs) > 0 && pageBytes+entryBytes > 1<<20 {
			hasMore = true
			break
		}
		pageBytes += entryBytes
		page.Logs = append(page.Logs, entry)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(page.Logs) > limit {
		page.Logs = page.Logs[:limit]
		hasMore = true
	}
	if hasMore {
		last := page.Logs[len(page.Logs)-1]
		page.NextCursor = encodeLogCursor(last.UnixMilli, strconv.FormatInt(last.ID, 10))
	}
	return page, nil
}
