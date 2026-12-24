package metrics

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func (s *SQLiteStore) loadKeyHistory(since time.Time, apiType string) (map[string]*KeyMetrics, error) {
	ctx := context.Background()
	keys := make(map[string]*KeyMetrics)
	return sqlitedb.ReadSnapshot(ctx, s.readDB, "Metrics", keys, func(tx *sql.Tx) (map[string]*KeyMetrics, error) {
		if err := loadKeyAggregates(tx, since.Unix(), apiType, keys); err != nil {
			return nil, fmt.Errorf("读取指标汇总失败: %w", err)
		}
		if len(keys) > 0 {
			if err := visitRecentRecordsPerKey(tx, since.Unix(), apiType, keys); err != nil {
				return nil, fmt.Errorf("读取近期指标失败: %w", err)
			}
		}
		return keys, nil
	})
}

func loadKeyAggregates(tx *sql.Tx, since int64, apiType string, keys map[string]*KeyMetrics) error {
	rows, err := tx.Query(`SELECT metrics_key, COUNT(*), COUNT(*) FILTER (WHERE success = 1),
		MAX(timestamp) FILTER (WHERE success = 1), MAX(timestamp) FILTER (WHERE success != 1)
		FROM request_records WHERE api_type = ? AND timestamp >= ? GROUP BY metrics_key`, apiType, since)
	if err != nil {
		return err
	}
	return sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		key := &KeyMetrics{}
		var success, failure sql.NullInt64
		if err := row.Scan(&key.MetricsKey, &key.RequestCount, &key.SuccessCount, &success, &failure); err != nil {
			return err
		}
		key.FailureCount = key.RequestCount - key.SuccessCount
		if success.Valid {
			t := time.Unix(success.Int64, 0)
			key.LastSuccessAt = &t
		}
		if failure.Valid {
			t := time.Unix(failure.Int64, 0)
			key.LastFailureAt = &t
		}
		key.requestHistory = make([]RequestRecord, 0, min(key.RequestCount, maxRequestHistoryPerKey))
		keys[key.MetricsKey] = key
		return nil
	})
}

func visitRecentRecordsPerKey(tx *sql.Tx, since int64, apiType string, keys map[string]*KeyMetrics) error {
	// 窗口只排名索引中的 ID，裁剪后再取明细。秒级时间戳相同时按写入顺序取尾部。
	rows, err := tx.Query(`WITH ranked AS (
		SELECT id, ROW_NUMBER() OVER (PARTITION BY metrics_key ORDER BY timestamp DESC, id DESC) AS position
		FROM request_records WHERE api_type = ? AND timestamp >= ?
	)
	SELECT r.metrics_key, r.base_url, r.key_mask, r.timestamp, r.success, r.input_tokens,
	       r.input_total_tokens, r.output_tokens, r.cache_creation_tokens, r.cache_read_tokens, r.model
	FROM ranked JOIN request_records r ON r.id = ranked.id
	WHERE ranked.position <= ? ORDER BY r.metrics_key, r.timestamp, r.id`, apiType, since, maxRequestHistoryPerKey)
	if err != nil {
		return err
	}
	return sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var id, url, mask string
		var stamp int64
		var success int
		var record RequestRecord
		if err := row.Scan(&id, &url, &mask, &stamp, &success, &record.InputTokens, &record.InputTotalTokens,
			&record.OutputTokens, &record.CacheCreationInputTokens, &record.CacheReadInputTokens, &record.Model); err != nil {
			return err
		}
		record.Timestamp, record.Success = time.Unix(stamp, 0), success == 1
		key := keys[id]
		key.BaseURL, key.KeyMask = url, mask
		key.requestHistory = append(key.requestHistory, record)
		return nil
	})
}
