package logs

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

func GetRequestLogs(store *metrics.RequestLogStore) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if !validateLogQuery(c, false) {
			return
		}
		limit, ok := positiveLogInt(c.Query("limit"), 50, 50)
		if !ok {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "limit 必须在 1～50 之间"})
			return
		}
		pageSize, ok := positiveLogInt(c.Query("pageSize"), limit, 100)
		if !ok {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "pageSize 必须在 1～100 之间"})
			return
		}
		page, ok := positiveLogInt(c.Query("page"), 1, 0)
		if !ok {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "invalid page"})
			return
		}
		from, to, ok := parseLogListRange(c)
		if !ok {
			return
		}
		retried, ok := parseOptionalBool(c, "retried")
		if !ok {
			return
		}
		stream, ok := parseOptionalBool(c, "stream")
		if !ok {
			return
		}

		logs, total, err := store.ListPage(c.Request.Context(), logger.RequestLogPageOptions{
			APIType: c.Query("type"), Page: page, PageSize: pageSize,
			From: from.UnixMilli(), To: to.UnixMilli(), Search: c.Query("q"),
			Channel: c.Query("channel"), Model: c.Query("model"), Status: c.Query("status"),
			ErrorType: c.Query("errorType"), RequestID: c.Query("requestId"),
			Upstream: c.Query("upstream"), KeyMask: c.Query("keyMask"),
			Retried: retried, Stream: stream, Sort: c.Query("sort"), Order: c.Query("order"),
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "failed to load request logs"})
			return
		}

		c.JSON(http.StatusOK, map[string]any{
			"logs": logs, "limit": pageSize, "total": total, "page": page, "pageSize": pageSize,
		})
	})
}

// 列表与统计共用过滤语义；显式未知值不能变成空结果或默认排序。
func validateLogQuery(c *common.Context, stats bool) bool {
	choices := map[string][]string{
		"type": {
			"messages", "responses", "gemini", "chat", "images", "embeddings", "decisions", "search",
			"cmd_gate", "llmgate", "skill_translation",
			"insights_review", "insights_profile", "insights_summary", "insights_persona", "insights_avatar", "insights_chat",
		},
		"status": {"completed", "failed", "cancelled", "interrupted", "blocked", "unknown"},
	}
	if stats {
		choices["dimensionSort"] = []string{"volume", "failures", "failureRate", "tokens", "duration"}
	} else {
		choices["sort"] = []string{"timestamp", "durationMs", "firstTokenMs", "inputTokens", "outputTokens", "totalTokens"}
		choices["order"] = []string{"asc", "desc"}
	}
	for name, allowed := range choices {
		if value := c.Query(name); value != "" && !slices.Contains(allowed, value) {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的参数 " + name})
			return false
		}
	}
	return true
}

func positiveLogInt(raw string, fallback, maximum int) (int, bool) {
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || maximum > 0 && value > maximum {
		return 0, false
	}
	return value, true
}

func parseOptionalBool(c *common.Context, name string) (*bool, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "invalid " + name})
		return nil, false
	}
	return &value, true
}

// 列表允许开放区间和相同的起止时间；自定义统计要求两个端点且起点严格早于终点。
func parseLogListRange(c *common.Context) (time.Time, time.Time, bool) {
	from, ok := parseRequestLogTime(c, "from")
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	to, ok := parseRequestLogTime(c, "to")
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "开始时间不能晚于结束时间"})
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

func parseRequestLogTime(c *common.Context, name string) (time.Time, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return time.Time{}, true
	}
	value, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的时间参数 " + name})
		return time.Time{}, false
	}
	return value, true
}

// ListLogDates 返回三张日志表中存在记录的本地日历日（倒序），供清理入口选择日期。
func ListLogDates(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "日志存储未初始化"})
			return
		}
		dates, err := store.ListAvailableDates(c.Request.Context())
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "failed to load log dates"})
			return
		}
		if dates == nil {
			dates = []logger.AvailableDate{}
		}
		c.JSON(http.StatusOK, map[string]any{"dates": dates})
	})
}

// purgeLogRequest 是清理请求体：scope=all 清空全部，scope=day 清理 date 指定的本地日历日。
type purgeLogRequest struct {
	Scope string `json:"scope"`
	Date  string `json:"date"`
}

// PurgeLogs 清理指定范围的日志及关联索引、无引用正文，数据库文件在后台收缩。
func PurgeLogs(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "日志存储未初始化"})
			return
		}
		var req purgeLogRequest
		if !common.BindJSONOrError(c, &req, "invalid request body") {
			return
		}
		options := logger.PurgeOptions{}
		switch strings.ToLower(strings.TrimSpace(req.Scope)) {
		case "compact":
			if err := store.Compact(c.Request.Context()); err != nil {
				c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			c.JSON(http.StatusOK, map[string]any{"success": true, "purged": logger.PurgeResult{}})
			return
		case "all":
			options.All = true
		case "day":
			options.Date = strings.TrimSpace(req.Date)
			if options.Date == "" {
				c.JSON(http.StatusBadRequest, map[string]any{"error": "date is required when scope is day"})
				return
			}
			if _, _, err := logger.LocalDayRange(options.Date); err != nil {
				c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
		default:
			c.JSON(http.StatusBadRequest, map[string]any{"error": "scope must be all, day or compact"})
			return
		}
		result, err := store.Purge(c.Request.Context(), options)
		if err != nil && !result.Committed {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, map[string]any{"success": true, "purged": result})
	})
}
