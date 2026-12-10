// 日志查询与入库规范化：查询只读连接，保持现有排序、限制和返回字段。
package logger

import (
	"context"
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/storage/logbody"
	"insistanan/api-proxy/internal/storage/sqlitedb"
	"time"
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
	return sqlitedb.CollectRows(rows, []TrafficLog{}, func(row sqlitedb.Scanner, entry *TrafficLog) error {
		var err error
		*entry, err = s.scanTrafficRow(row)
		return err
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

func normalizeAppLog(entry AppLog) AppLog {
	now := time.Now()
	if entry.UnixMilli == 0 {
		if parsed, err := time.Parse(time.RFC3339Nano, entry.Timestamp); err == nil {
			entry.UnixMilli = parsed.UnixMilli()
			now = parsed
		} else {
			entry.UnixMilli = now.UnixMilli()
		}
	} else {
		now = time.UnixMilli(entry.UnixMilli)
	}
	if entry.Timestamp == "" {
		entry.Timestamp = now.UTC().Format(time.RFC3339Nano)
	}
	return entry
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
