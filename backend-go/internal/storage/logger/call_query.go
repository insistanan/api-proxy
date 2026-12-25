package logger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type LogCallSummary struct {
	Summary         SystemLogSummary `json:"summary"`
	AttemptCount    int64            `json:"attemptCount"`
	AttemptsVersion int64            `json:"attemptsVersion"`
}

type LogCallsPage struct {
	Calls      []LogCallSummary `json:"calls"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

type LogCallAttempts struct {
	Attempts []json.RawMessage `json:"attempts"`
	Limited  bool              `json:"limited"`
	Notice   string            `json:"notice"`
}

// 有明确 attemptId 的记录按 ID 去重；旧记录缺少 ID 时逐条保留，不猜测关联。
const attemptRecordKeySQL = `CASE WHEN COALESCE(json_extract(payload_json, '$.attemptId'), '') = ''
	THEN 'row:' || id ELSE 'attempt:' || json_extract(payload_json, '$.attemptId') END`

// ListLogCalls 先按调用分页，再统计该调用的全部尝试；不下载任何请求或响应正文。
// 用开始记录时间分页，调用结束时不会因为更新时间变化跨页移动。
func (s *Store) ListLogCalls(ctx context.Context, opts LogConversationListOptions) (LogCallsPage, error) {
	page := LogCallsPage{Calls: []LogCallSummary{}}
	if s == nil || !s.requestIndex {
		return page, fmt.Errorf("日志调用索引不可用")
	}
	limit := logPageLimit(opts.Limit, 50)
	filter, args := requestIndexPredicate(opts, s.bootID)
	query := `SELECT summary_json, boot_id FROM log_request_index i WHERE 1 = 1` + filter
	query, args, err := startedLogPage(query, args, opts.Cursor, logCursor{}, limit)
	if err != nil {
		return page, err
	}
	tx, err := s.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, fmt.Errorf("开启模型调用查询事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return page, fmt.Errorf("查询模型调用失败: %w", err)
	}
	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var call LogCallSummary
		var body, bootID string
		if err := row.Scan(&body, &bootID); err != nil {
			return err
		}
		var err error
		call.Summary, err = s.decodeIndexedSummary(body, bootID)
		if err == nil {
			page.Calls = append(page.Calls, call)
		}
		return err
	})
	if err != nil {
		return page, err
	}
	if len(page.Calls) > limit {
		page.Calls = page.Calls[:limit]
		last := page.Calls[len(page.Calls)-1].Summary
		page.NextCursor = encodeLogCursor(last.StartedAt, last.RequestID)
	}
	if len(page.Calls) > 0 {
		ids := make([]string, 0, len(page.Calls))
		for i := range page.Calls {
			if page.Calls[i].Summary.RequestID != "" {
				ids = append(ids, page.Calls[i].Summary.RequestID)
			}
		}
		if len(ids) > 0 {
			placeholders, batchArgs := sqlitedb.InClause(ids)
			statsRows, err := tx.QueryContext(ctx, `SELECT request_id, COUNT(DISTINCT `+attemptRecordKeySQL+`), COALESCE(MAX(id), 0)
				FROM request_logs WHERE request_id IN (`+placeholders+`) GROUP BY request_id`, batchArgs...)
			if err != nil {
				return page, fmt.Errorf("查询调用尝试汇总失败: %w", err)
			}
			type attemptStat struct {
				count   int64
				version int64
			}
			statsByReq := make(map[string]attemptStat, len(ids))
			err = sqlitedb.VisitRows(statsRows, func(row sqlitedb.Scanner) error {
				var reqID string
				var st attemptStat
				if err := row.Scan(&reqID, &st.count, &st.version); err != nil {
					return err
				}
				statsByReq[reqID] = st
				return nil
			})
			if err != nil {
				return page, err
			}
			for i := range page.Calls {
				if st, ok := statsByReq[page.Calls[i].Summary.RequestID]; ok {
					page.Calls[i].AttemptCount = st.count
					page.Calls[i].AttemptsVersion = st.version
				}
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return page, err
	}
	return page, nil
}

// GetLogCallAttempts 只查询单次调用的指标，独立于正文详情和会话工具关联。
func (s *Store) GetLogCallAttempts(ctx context.Context, requestID string) (LogCallAttempts, error) {
	page := LogCallAttempts{Attempts: []json.RawMessage{}, Notice: "按记录时间展示已观测尝试；相同尝试 ID 仅保留最后一条记录。缺少 ID 的旧记录无法确认是否重复，次数不代表实际计费次数。"}
	if s == nil || !s.requestIndex {
		return page, fmt.Errorf("日志调用索引不可用")
	}
	tx, err := s.readDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return page, fmt.Errorf("开始调用尝试查询失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Logger")
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT 1 FROM log_request_index WHERE request_id = ?`, requestID).Scan(&exists); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return page, ErrLogGroupNotFound
		}
		return page, fmt.Errorf("查询调用标识失败: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT payload_json FROM (
		SELECT payload_json, unix_milli, id,
			MIN(unix_milli) OVER (PARTITION BY `+attemptRecordKeySQL+`) AS first_at,
			MIN(id) OVER (PARTITION BY `+attemptRecordKeySQL+`) AS first_id,
			ROW_NUMBER() OVER (
			PARTITION BY `+attemptRecordKeySQL+` ORDER BY unix_milli DESC, id DESC) AS position
		FROM request_logs WHERE request_id = ?
	) WHERE position = 1 ORDER BY first_at, first_id LIMIT 101`, requestID)
	if err != nil {
		return page, fmt.Errorf("查询调用尝试失败: %w", err)
	}
	defer rows.Close()
	bytes := 0
	for rows.Next() {
		var body []byte
		if err := rows.Scan(&body); err != nil {
			return page, err
		}
		if len(page.Attempts) >= 100 || (len(page.Attempts) > 0 && bytes+len(body) > 1<<20) {
			page.Limited = true
			break
		}
		if len(body) > 1<<20 {
			return page, fmt.Errorf("单条尝试指标超过 1 MiB 查询上限，请使用 CLI 查询")
		}
		if !json.Valid(body) {
			return page, fmt.Errorf("调用尝试指标不是有效 JSON")
		}
		bytes += len(body)
		page.Attempts = append(page.Attempts, json.RawMessage(body))
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if err := rows.Close(); err != nil {
		return page, err
	}
	if err := tx.Commit(); err != nil {
		return page, err
	}
	return page, nil
}
