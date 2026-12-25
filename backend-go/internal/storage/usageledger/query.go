// 账本查询：状态、日历、每日明细与成长用量边界。

package usageledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type Status struct {
	EnabledAt *time.Time `json:"enabledAt"`
	TimeZone  string     `json:"timeZone"`
	Today     string     `json:"today"`
	SyncIssue bool       `json:"syncIssue"`
}

type Day struct {
	Date     string `json:"date"`
	Tokens   int64  `json:"tokens"`
	Coverage string `json:"coverage"`
}

type Tokens struct {
	Input         int64 `json:"input"`
	InputTotal    int64 `json:"inputTotal"`
	Output        int64 `json:"output"`
	CacheCreation int64 `json:"cacheCreation"`
	CacheRead     int64 `json:"cacheRead"`
}

type UsageTotal struct {
	Tokens
	Attempts int64 `json:"attempts"`
}

type Model struct {
	Name   string `json:"name"`
	Tokens int64  `json:"tokens"`
}

type Detail struct {
	Day
	Upstream        UsageTotal `json:"upstream"`
	Estimated       UsageTotal `json:"estimated"`
	MissingAttempts int64      `json:"missingAttempts"`
	Models          []Model    `json:"models"`
	PeakHour        *time.Time `json:"peakHour"`
	UpdatedAt       *time.Time `json:"updatedAt"`
	TimeZone        string     `json:"timeZone"`
	Revision        int64      `json:"revision"`
	LateUpdate      bool       `json:"lateUpdate"`
}

func (s *Store) Status(now time.Time) Status {
	active := s.active.Load()
	if active == nil {
		return Status{Today: now.Format(dayFormat)}
	}
	start := time.UnixMilli(active.start).In(active.zone)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return Status{EnabledAt: &start, TimeZone: active.zone.String(), Today: now.In(active.zone).Format(dayFormat),
		SyncIssue: s.writeFailed || s.pendingLosses || len(s.losses) > 0}
}

func (s *Store) Calendar(ctx context.Context, year int, now time.Time) ([]Day, error) {
	from := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(1, 0, 0)
	return s.daysInRange(ctx, from, to, now)
}

func (s *Store) daysInRange(ctx context.Context, from, to, now time.Time) ([]Day, error) {
	active := s.active.Load()
	if active == nil {
		return []Day{}, nil
	}
	coverage := active.coverageWindow(now)
	fromDay, toDay := from.Format(dayFormat), to.Format(dayFormat)
	query := `SELECT day,
SUM(CASE WHEN source = 'upstream' THEN ` + bucketTotalSQL + ` ELSE 0 END),
MAX(CASE WHEN source != 'upstream' THEN 1 ELSE 0 END)
FROM usage_buckets WHERE day >= ? AND day < ? GROUP BY day`
	return sqlitedb.TxResult(ctx, s.readDB, &sql.TxOptions{ReadOnly: true}, "UsageLedger", func(tx *sql.Tx) ([]Day, error) {
		rows, err := tx.QueryContext(ctx, query, fromDay, toDay)
		if err != nil {
			return nil, err
		}
		values := make(map[string]Day)
		if err := sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
			var day Day
			var incomplete bool
			if err := row.Scan(&day.Date, &day.Tokens, &incomplete); err != nil {
				return err
			}
			if incomplete {
				day.Coverage = "partial"
			}
			values[day.Date] = day
			return nil
		}); err != nil {
			return nil, err
		}
		rows, err = tx.QueryContext(ctx, `SELECT start_day, end_day FROM usage_gaps WHERE end_day >= ? AND start_day < ? ORDER BY start_day`, fromDay, toDay)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		type dateRange struct{ start, end string }
		gaps, err := sqlitedb.CollectRows(rows, []dateRange(nil), func(row sqlitedb.Scanner, bounds *dateRange) error {
			return row.Scan(&bounds.start, &bounds.end)
		})
		if err != nil {
			return nil, err
		}
		dayCount := max(0, int(to.Sub(from)/(24*time.Hour))+1)
		result := make([]Day, 0, dayCount)
		for at := from; at.Before(to); at = at.AddDate(0, 0, 1) {
			key := at.Format(dayFormat)
			day := values[key]
			day.Date = key
			// 日期和缺口都按起点递增；已结束的缺口不会再覆盖后续日期。
			for len(gaps) > 0 && gaps[0].end < key {
				gaps = gaps[1:]
			}
			inGap := len(gaps) > 0 && gaps[0].start <= key
			day.Coverage = coverage.status(key, day.Coverage == "partial" || inGap)
			result = append(result, day)
		}
		return result, nil
	})
}

type coverageWindow struct {
	first, today string
	partialFirst bool
}

func (active *recording) coverageWindow(now time.Time) coverageWindow {
	start := time.UnixMilli(active.start).In(active.zone)
	return coverageWindow{
		first:        start.Format(dayFormat),
		today:        now.In(active.zone).Format(dayFormat),
		partialFirst: start.Hour() != 0 || start.Minute() != 0 || start.Second() != 0 || start.Nanosecond() != 0,
	}
}

func (w coverageWindow) status(date string, incomplete bool) string {
	if date > w.today || date < w.first {
		return "unrecorded"
	}
	if incomplete || (date == w.first && w.partialFirst) {
		return "partial"
	}
	if date == w.today {
		return "open"
	}
	return "complete"
}

func (s *Store) Daily(ctx context.Context, date string, now time.Time) (Detail, error) {
	detail := Detail{Day: Day{Date: date, Coverage: "unrecorded"}, Models: []Model{}}
	active := s.active.Load()
	if active == nil {
		return detail, nil
	}
	detail.TimeZone = active.zone.String()
	if _, err := time.Parse(dayFormat, date); err != nil {
		return detail, fmt.Errorf("无效的统计日期: %w", err)
	}
	coverage := active.coverageWindow(now)
	if coverage.status(date, false) == "unrecorded" {
		return detail, nil
	}
	return sqlitedb.ReadSnapshot(ctx, s.readDB, "UsageLedger", detail, func(tx *sql.Tx) (Detail, error) {
		var gap bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM usage_gaps WHERE start_day <= ? AND end_day >= ?)`, date, date).Scan(&gap); err != nil {
			return detail, err
		}
		rows, err := tx.QueryContext(ctx, `SELECT source, SUM(input), SUM(input_total), SUM(output), SUM(creation), SUM(cache_read), SUM(attempts), MAX(updated)
FROM usage_buckets WHERE day = ? GROUP BY source`, date)
		if err != nil {
			return detail, err
		}
		var updated int64
		if err := sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
			var source string
			var value UsageTotal
			var stamp int64
			if err := row.Scan(&source, &value.Input, &value.InputTotal, &value.Output, &value.CacheCreation, &value.CacheRead, &value.Attempts, &stamp); err != nil {
				return err
			}
			updated = max(updated, stamp)
			switch source {
			case "upstream":
				detail.Upstream = value
			case "estimated":
				detail.Estimated = value
			case "missing":
				detail.MissingAttempts = value.Attempts
			}
			return nil
		}); err != nil {
			return detail, err
		}
		detail.Coverage = coverage.status(date, gap || detail.Estimated.Attempts > 0 || detail.MissingAttempts > 0)
		// 总量用归一后的输入总量：input 对部分上游只是未缓存余量，直接与缓存相加会重复计数。
		detail.Tokens = detail.Upstream.InputTotal + detail.Upstream.Output
		// 由已去重的事实与覆盖缺口推导，已有账本也能得到稳定的票据版本。
		detail.Revision = 1 + detail.Upstream.Attempts + detail.Estimated.Attempts + detail.MissingAttempts
		if gap {
			detail.Revision++
		}
		if updated > 0 {
			stamp := time.UnixMilli(updated).In(active.zone)
			detail.UpdatedAt = &stamp
			detail.LateUpdate = date < stamp.Format(dayFormat)
		}
		if detail.Tokens > 0 {
			query := `SELECT hour_ms FROM usage_buckets WHERE day = ? AND source = 'upstream'
GROUP BY hour_ms ORDER BY SUM(` + bucketTotalSQL + `) DESC, hour_ms LIMIT 1`
			var hour int64
			if err := tx.QueryRowContext(ctx, query, date).Scan(&hour); err != nil {
				return detail, err
			}
			peak := time.UnixMilli(hour).In(active.zone)
			detail.PeakHour = &peak
			rows, err := tx.QueryContext(ctx, `SELECT model, SUM(`+bucketTotalSQL+`) AS total
FROM usage_buckets WHERE day = ? AND source = 'upstream' GROUP BY model ORDER BY total DESC, model LIMIT 12`, date)
			if err != nil {
				return detail, err
			}
			detail.Models, err = sqlitedb.CollectRows(rows, detail.Models, func(row sqlitedb.Scanner, model *Model) error {
				return row.Scan(&model.Name, &model.Tokens)
			})
			if err != nil {
				return detail, err
			}
		}
		return detail, nil
	})
}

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
