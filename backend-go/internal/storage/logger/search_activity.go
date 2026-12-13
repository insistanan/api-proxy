package logger

import (
	"context"
	"fmt"
	"time"

	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

const (
	searchActivitySegmentSeconds = 6
	searchActivitySegmentCount   = 150
	searchActivityRecentDuration = searchActivitySegmentCount * searchActivitySegmentSeconds * time.Second
)

type SearchActivitySegment struct {
	RequestCount int64 `json:"requestCount"`
	SuccessCount int64 `json:"successCount"`
	FailureCount int64 `json:"failureCount"`
}

type SearchTimeWindowStats struct {
	RequestCount int64   `json:"requestCount"`
	SuccessCount int64   `json:"successCount"`
	FailureCount int64   `json:"failureCount"`
	SuccessRate  float64 `json:"successRate"`
}

type SearchChannelActivity struct {
	Segments      []SearchActivitySegment          `json:"segments"`
	RPM           float64                          `json:"rpm"`
	TimeWindows   map[string]SearchTimeWindowStats `json:"timeWindows"`
	AvgDurationMs int64                            `json:"avgDurationMs,omitempty"`
	LastUsedAt    string                           `json:"lastUsedAt,omitempty"`
}

func newSearchChannelActivity() *SearchChannelActivity {
	return &SearchChannelActivity{
		Segments: make([]SearchActivitySegment, searchActivitySegmentCount),
		TimeWindows: map[string]SearchTimeWindowStats{
			"15m": {}, "1h": {}, "6h": {}, "24h": {},
		},
	}
}

func (a *SearchChannelActivity) addWindow(key string, success bool) {
	w := a.TimeWindows[key]
	w.RequestCount++
	if success {
		w.SuccessCount++
	} else {
		w.FailureCount++
	}
	w.SuccessRate = float64(w.SuccessCount) / float64(w.RequestCount) * 100
	a.TimeWindows[key] = w
}

// QuerySearchChannelActivity 按搜索渠道 ID 汇总最近 24 小时统计与最近 15 分钟 6 秒分段波形。
func (s *Store) QuerySearchChannelActivity(ctx context.Context, now time.Time) (map[string]SearchChannelActivity, error) {
	result := map[string]SearchChannelActivity{}
	if s == nil || s.readDB == nil {
		return result, nil
	}
	if now.IsZero() {
		now = time.Now()
	}

	end := time.Unix((now.Unix()/searchActivitySegmentSeconds+1)*searchActivitySegmentSeconds, 0)
	recentStart := end.Add(-searchActivityRecentDuration)
	from15m := now.Add(-15 * time.Minute).UnixMilli()
	from1h := now.Add(-time.Hour).UnixMilli()
	from6h := now.Add(-6 * time.Hour).UnixMilli()
	from24h := now.Add(-24 * time.Hour).UnixMilli()

	rows, err := s.readDB.QueryContext(ctx,
		`SELECT unix_milli, timestamp, payload_json FROM request_logs WHERE api_type = 'search' AND unix_milli >= ? AND unix_milli <= ? ORDER BY unix_milli ASC, id ASC`,
		from24h, end.UnixMilli(),
	)
	if err != nil {
		return nil, fmt.Errorf("查询搜索渠道活跃度失败: %w", err)
	}

	items := map[string]*SearchChannelActivity{}
	recentDurationSum := map[string]int64{}
	recentCount := map[string]int64{}

	err = sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		var unixMilli int64
		var ts, payload string
		if err := row.Scan(&unixMilli, &ts, &payload); err != nil {
			return err
		}
		var channelID string
		var success bool
		var durationMs int64
		gjson.Parse(payload).ForEach(func(key, value gjson.Result) bool {
			switch key.Str {
			case "searchChannelId":
				if value.Type == gjson.String {
					channelID = value.Str
				}
			case "success":
				success = value.Bool()
			case "durationMs":
				durationMs = value.Int()
			}
			return true
		})
		if channelID == "" {
			return nil
		}
		item := items[channelID]
		if item == nil {
			item = newSearchChannelActivity()
			items[channelID] = item
		}
		if ts != "" {
			item.LastUsedAt = ts
		}
		item.addWindow("24h", success)
		if unixMilli >= from6h {
			item.addWindow("6h", success)
		}
		if unixMilli >= from1h {
			item.addWindow("1h", success)
		}
		if unixMilli >= from15m {
			item.addWindow("15m", success)
			if durationMs > 0 {
				recentDurationSum[channelID] += durationMs
				recentCount[channelID]++
			}
		}
		if unixMilli >= recentStart.UnixMilli() && unixMilli < end.UnixMilli() {
			idx := int((unixMilli - recentStart.UnixMilli()) / (searchActivitySegmentSeconds * 1000))
			if idx >= 0 && idx < len(item.Segments) {
				seg := &item.Segments[idx]
				seg.RequestCount++
				if success {
					seg.SuccessCount++
				} else {
					seg.FailureCount++
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("聚合搜索渠道活跃度失败: %w", err)
	}

	for id, item := range items {
		var totalRecent int64
		for _, seg := range item.Segments {
			totalRecent += seg.RequestCount
		}
		item.RPM = float64(totalRecent) / searchActivityRecentDuration.Minutes()
		if n := recentCount[id]; n > 0 {
			item.AvgDurationMs = recentDurationSum[id] / n
		}
		result[id] = *item
	}
	return result, nil
}
