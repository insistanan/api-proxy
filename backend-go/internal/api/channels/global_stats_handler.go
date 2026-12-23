package channels

import (
	"net/http"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/storage/metrics"
)

// GetGlobalStatsHistory 获取全局统计历史数据
// GET /api/{messages|responses}/global/stats/history?duration={1h|6h|24h|today}
func GetGlobalStatsHistory(metricsManager *metrics.MetricsManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		// 非正时长返回空历史，非正分段按一分钟处理。
		window, ok := readHistoryRange(c, historyRangeOptions{defaultDuration: "24h", allowToday: true, allowNonPositive: true})
		if !ok {
			return
		}
		result := metricsManager.GetGlobalHistoricalStatsWithTokens(window.duration, window.interval)
		if window.today {
			result.Summary.Duration = "today"
		}
		c.JSON(200, result)
	})
}

type historyRange struct {
	duration time.Duration
	interval time.Duration
	today    bool
}

type historyRangeOptions struct {
	defaultDuration  string
	allowToday       bool
	allowNonPositive bool
}

func readHistoryRange(c *common.Context, options historyRangeOptions) (historyRange, bool) {
	raw := c.DefaultQuery("duration", options.defaultDuration)
	result := historyRange{today: options.allowToday && raw == "today"}
	if result.today {
		result.duration = max(metrics.CalculateTodayDuration(), time.Minute)
	} else {
		duration, err := time.ParseDuration(raw)
		if err != nil || (duration <= 0 && !options.allowNonPositive) {
			message := "Invalid duration parameter"
			if options.allowToday {
				message += ". Use: 1h, 6h, 24h, or today"
			}
			c.JSON(400, map[string]any{"error": message})
			return historyRange{}, false
		}
		result.duration = duration
	}
	// 内存只保留 24 小时的请求历史。
	result.duration = min(result.duration, 24*time.Hour)

	if raw := c.Query("interval"); raw != "" {
		interval, err := time.ParseDuration(raw)
		if err != nil || (interval <= 0 && !options.allowNonPositive) {
			c.JSON(400, map[string]any{"error": "Invalid interval parameter"})
			return historyRange{}, false
		}
		result.interval = max(interval, time.Minute)
		return result, true
	}

	// 时间范围越长，分段越粗，避免图表过密。
	switch {
	case result.duration <= time.Hour:
		result.interval = time.Minute
	case result.duration <= 6*time.Hour:
		result.interval = 5 * time.Minute
	default:
		result.interval = 15 * time.Minute
	}
	return result, true
}
