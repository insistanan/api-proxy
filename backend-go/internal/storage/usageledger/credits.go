package usageledger

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func (s *Store) Credits(ctx context.Context, after int64) ([]tokenusage.Credit, error) {
	rows, err := s.readDB.QueryContext(ctx, `SELECT seq, input_total + output, at_ms, substr(protocol,1,16)='cache_keepalive/'
FROM usage_facts WHERE seq > ? AND source = 'upstream' ORDER BY seq LIMIT ?`, after, tokenusage.GrowthCreditBatchSize)
	if err != nil {
		return nil, err
	}
	return sqlitedb.CollectRows(rows, []tokenusage.Credit(nil), func(row sqlitedb.Scanner, item *tokenusage.Credit) error {
		return row.Scan(&item.Cursor, &item.Tokens, &item.At, &item.Keepalive)
	})
}

// GrowthReplayBoundary 在同一个快照中固定历史游标和最新活动时间；同毫秒或迟到事实不会延长重放。
func (s *Store) GrowthReplayBoundary(ctx context.Context) (cursor, at int64, err error) {
	type boundary struct{ cursor, at int64 }
	res, err := sqlitedb.TxResult(ctx, s.readDB, &sql.TxOptions{ReadOnly: true}, "UsageLedger", func(tx *sql.Tx) (boundary, error) {
		var out boundary
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM usage_facts WHERE source = 'upstream'`).Scan(&out.cursor); err != nil {
			return out, err
		}
		if err := tx.QueryRowContext(ctx, `SELECT at_ms FROM usage_facts WHERE source = 'upstream' AND input_total + output > 0 ORDER BY at_ms DESC LIMIT 1`).Scan(&out.at); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
		return out, nil
	})
	return res.cursor, res.at, err
}

// LatestGrowthUsage 用于回访时核对尚未被森林消费的用量，避免把消费延迟误判为闲置。
func (s *Store) LatestGrowthUsage(ctx context.Context) (int64, error) {
	var at int64
	err := s.readDB.QueryRowContext(ctx, `SELECT at_ms FROM usage_facts
WHERE source = 'upstream' AND input_total + output > 0 ORDER BY at_ms DESC LIMIT 1`).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return at, err
}

// PreviousGrowthUsage 按实际时间查找前一次用量，不受森林消费分页和事实入账顺序影响。
func (s *Store) PreviousGrowthUsage(ctx context.Context, before int64) (int64, error) {
	var at int64
	err := s.readDB.QueryRowContext(ctx, `SELECT at_ms FROM usage_facts
WHERE source = 'upstream' AND at_ms < ? AND input_total + output > 0 ORDER BY at_ms DESC LIMIT 1`, before).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return at, err
}

func (s *Store) GrowthDate(now time.Time) string {
	active := s.active.Load()
	if active == nil {
		return ""
	}
	return now.In(active.zone).Format(dayFormat)
}

// available 区分已完成判定但历史不足，与账本故障期间无法判定。
func (s *Store) GrowthBaseline(ctx context.Context, now time.Time) (value int64, available bool, err error) {
	status := s.Status(now)
	if status.EnabledAt == nil || status.SyncIssue {
		return 0, false, nil
	}
	today, err := time.Parse(dayFormat, status.Today)
	if err != nil {
		return 0, false, err
	}
	first := today.AddDate(0, 0, -28)
	days, err := s.daysInRange(ctx, first, today, now)
	if err != nil {
		return 0, false, err
	}
	var total, recorded, activeDays int64
	for _, day := range days {
		if day.Coverage != "complete" {
			continue
		}
		recorded++
		total += day.Tokens
		if day.Tokens > 0 {
			activeDays++
		}
	}
	if s.Status(now).SyncIssue {
		return 0, false, nil
	}
	if recorded < 14 || activeDays < 7 {
		return 0, true, nil
	}
	return max(1, total/recorded), true, nil
}
