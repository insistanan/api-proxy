package logs

import (
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/storage/logger"
)

func logPageLimit(c *common.Context, defaultLimit int) (int, bool) {
	limit, ok := positiveLogInt(c.Query("limit"), defaultLimit, 100)
	if !ok {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "limit 必须在 1 到 100 之间"})
	}
	return limit, ok
}

func logSearch(c *common.Context) (string, bool) {
	search := strings.TrimSpace(c.Query("q"))
	if utf8.RuneCountInString(search) > 200 {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "搜索内容不能超过 200 个字符"})
		return "", false
	}
	return search, true
}

func writeLogPageError(c *common.Context, err error) {
	status := http.StatusInternalServerError
	if errors.Is(err, logger.ErrInvalidLogCursor) {
		status = http.StatusBadRequest
	} else if errors.Is(err, logger.ErrLogGroupNotFound) {
		status = http.StatusNotFound
	} else if errors.Is(err, logger.ErrLogDetailTooLarge) {
		status = http.StatusRequestEntityTooLarge
	}
	c.JSON(status, map[string]any{"error": err.Error()})
}

func logListOptions(c *common.Context) (logger.LogConversationListOptions, bool) {
	var opts logger.LogConversationListOptions
	limit, ok := logPageLimit(c, 50)
	if !ok {
		return opts, false
	}
	search, ok := logSearch(c)
	if !ok {
		return opts, false
	}
	status := c.Query("status")
	switch status {
	case "", "completed", "failed", "processing", "retrying", "cancelled", "interrupted", "blocked":
	default:
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的调用状态"})
		return opts, false
	}
	from, to, ok := parseLogListRange(c)
	if !ok {
		return opts, false
	}
	var fromMilli, toMilli int64
	if !from.IsZero() {
		fromMilli = from.UnixMilli()
	}
	if !to.IsZero() {
		toMilli = to.UnixMilli()
	}
	return logger.LogConversationListOptions{
		APIType: c.Query("type"), Cursor: c.Query("cursor"), Limit: limit,
		Search: search, Status: status, From: fromMilli, To: toMilli,
	}, true
}

func GetLogConversations(store *logger.Store, registry *conversation.Registry) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		opts, ok := logListOptions(c)
		if !ok {
			return
		}
		page, err := store.ListLogConversations(c.Request.Context(), opts)
		if err != nil {
			writeLogPageError(c, err)
			return
		}
		// 名称由会话注册表实时提供，不写入日志索引；改名、删除后无需重建日志。
		if registry != nil {
			for index := range page.Conversations {
				group := &page.Conversations[index]
				if group.Latest.ConversationID == "" {
					continue
				}
				record, err := registry.Lookup(c.Request.Context(), group.Latest.ConversationID)
				if err != nil {
					c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
					return
				}
				if record != nil && strings.EqualFold(record.APIKind, group.Latest.APIType) {
					group.Name = record.Name
				}
			}
		}
		c.JSON(http.StatusOK, page)
	})
}

func GetLogCalls(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		opts, ok := logListOptions(c)
		if !ok {
			return
		}
		page, err := store.ListLogCalls(c.Request.Context(), opts)
		writeLogPage(c, page, err)
	})
}

func GetLogCallAttempts(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		requestID := strings.TrimSpace(c.Query("requestId"))
		if requestID == "" || len(requestID) > 2048 {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "缺少或无效的调用标识"})
			return
		}
		page, err := store.GetLogCallAttempts(c.Request.Context(), requestID)
		writeLogPage(c, page, err)
	})
}

func GetLogConversationRequests(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		limit, ok := logPageLimit(c, 20)
		if !ok {
			return
		}
		page, err := store.ListLogConversationRequests(c.Request.Context(), logger.LogConversationRequestOptions{
			Key: c.Query("key"), Before: c.Query("before"), Anchor: c.Query("anchor"), Limit: limit,
		})
		if err != nil {
			writeLogPageError(c, err)
			return
		}
		c.JSON(http.StatusOK, page)
	})
}

func GetLogContextOverview(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		key := strings.TrimSpace(c.Query("key"))
		if key == "" || len(key) > 2048 {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "缺少或无效的会话标识"})
			return
		}
		overview, err := store.GetContextOverview(c.Request.Context(), key)
		writeLogPage(c, overview, err)
	})
}

func GetRuntimeLogs(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		limit, ok := logPageLimit(c, 100)
		if !ok {
			return
		}
		search, ok := logSearch(c)
		if !ok {
			return
		}
		page, err := store.ListRuntimeLogs(c.Request.Context(), logger.RuntimeLogOptions{Search: search, Before: c.Query("before"), Limit: limit})
		writeLogPage(c, page, err)
	})
}

func GetLogStorageStatus(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		status, err := store.GetStorageStatus(c.Request.Context())
		writeLogPage(c, status, err)
	})
}

func GetSystemLogs(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		limit, ok := positiveLogInt(c.Query("limit"), 100, 0)
		if !ok {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "invalid limit"})
			return
		}
		limit = min(limit, 200)

		logs, err := store.ListSystemLogSummaries(c.Request.Context(), logger.SystemLogListOptions{
			APIType: c.Query("type"),
			Limit:   limit,
		})
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": "failed to load system logs"})
			return
		}
		if logs == nil {
			logs = []logger.SystemLogSummary{}
		}

		c.JSON(http.StatusOK, map[string]any{
			"logs":  logs,
			"limit": limit,
		})
	})
}

func GetSystemLog(store *logger.Store) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		requestID := strings.TrimSpace(c.Param("requestId"))
		if requestID == "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "missing requestId"})
			return
		}
		detail, err := store.GetSystemLogDetail(c.Request.Context(), requestID)
		if err != nil {
			writeLogPageError(c, err)
			return
		}
		if detail == nil {
			c.JSON(http.StatusNotFound, map[string]any{"error": "system log not found"})
			return
		}
		c.JSON(http.StatusOK, detail)
	})
}

func writeLogPage(c *common.Context, result any, err error) {
	if err != nil {
		writeLogPageError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
