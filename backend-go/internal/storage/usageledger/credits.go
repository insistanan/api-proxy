package usageledger

import (
	"context"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
)

func (s *Store) Credits(ctx context.Context, after int64) ([]tokenusage.Credit, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT seq, input_total + output, at_ms, substr(protocol,1,16)='cache_keepalive/'
FROM usage_facts WHERE seq > ? AND source = 'upstream' ORDER BY seq LIMIT ?`, after, tokenusage.GrowthCreditBatchSize)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var credits []tokenusage.Credit
	for rows.Next() {
		var item tokenusage.Credit
		if err := rows.Scan(&item.Cursor, &item.Tokens, &item.At, &item.Keepalive); err != nil {
			return nil, err
		}
		credits = append(credits, item)
	}
	return credits, rows.Err()
}

// GrowthReplayBoundary 在同一个快照中固定历史游标和最新活动时间；同毫秒或迟到事实不会延长重放。
func (s *Store) GrowthReplayBoundary(ctx context.Context) (cursor, at int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0),COALESCE(MAX(CASE WHEN input_total + output > 0 THEN at_ms ELSE 0 END),0) FROM usage_facts WHERE source='upstream'`).Scan(&cursor, &at)
	return
}

// LatestGrowthUsage 用于回访时核对尚未被森林消费的用量，避免把消费延迟误判为闲置。
func (s *Store) LatestGrowthUsage(ctx context.Context) (int64, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(at_ms),0) FROM usage_facts
WHERE source='upstream' AND input_total + output > 0`).Scan(&at)
	return at, err
}

// PreviousGrowthUsage 按实际时间查找前一次用量，不受森林消费分页和事实入账顺序影响。
func (s *Store) PreviousGrowthUsage(ctx context.Context, before int64) (int64, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(at_ms),0) FROM usage_facts
WHERE at_ms<? AND source='upstream' AND input_total + output > 0`, before).Scan(&at)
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
	firstDay := first.Format(dayFormat)
	var total, recorded, activeDays int64
	for year := first.Year(); year <= today.Year(); year++ {
		days, err := s.Calendar(ctx, year, now)
		if err != nil {
			return 0, false, err
		}
		for _, day := range days {
			if day.Date < firstDay || day.Date >= status.Today || day.Coverage != "complete" {
				continue
			}
			recorded++
			total += day.Tokens
			if day.Tokens > 0 {
				activeDays++
			}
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
