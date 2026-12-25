package insights

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/insights"
)

func writeInsightsError(c *common.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, insights.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, insights.ErrConflict), errors.Is(err, insights.ErrBusy), errors.Is(err, insights.ErrDailyLimit):
		status = http.StatusConflict
	case errors.Is(err, insights.ErrInvalidInput):
		status = http.StatusBadRequest
	}
	c.JSON(status, map[string]any{"error": err.Error()})
}
func queryLimit(c *common.Context, fallback int) (int, bool) {
	raw := c.Query("limit")
	if raw == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "limit 无效"})
		return 0, false
	}
	return value, true
}
func sessionKey(c *common.Context) (string, bool) {
	data, err := base64.RawURLEncoding.DecodeString(c.Param("key"))
	if err != nil || len(data) == 0 {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "会话 key 必须是 base64url"})
		return "", false
	}
	return string(data), true
}
func registerReviews(group common.Router, store *insights.Store, service *insights.Service) {
	routes := group.With(common.NoStoreMiddleware)
	routes.Get("/insights/sessions", common.Handle(func(c *common.Context) {
		limit, ok := queryLimit(c, 30)
		if !ok {
			return
		}
		page, err := store.Sessions(c.Request.Context(), insights.SessionQuery{Cursor: c.Query("cursor"), Search: c.Query("search"), Filter: c.Query("filter"), Limit: limit})
		common.WriteJSON(c, http.StatusOK, page, err, writeInsightsError)
	}))
	routes.Head("/insights/sessions/{key}", common.Handle(func(c *common.Context) {
		key, ok := sessionKey(c)
		if !ok {
			return
		}
		exists, err := store.HasSession(c.Request.Context(), key)
		if err != nil {
			writeInsightsError(c, err)
			return
		}
		if !exists {
			c.Status(http.StatusNotFound)
			return
		}
		c.Status(http.StatusNoContent)
	}))
	routes.Get("/insights/sessions/{key}", common.Handle(func(c *common.Context) {
		key, ok := sessionKey(c)
		if !ok {
			return
		}
		detail, err := store.Session(c.Request.Context(), key, c.Query("filtered") == "1")
		common.WriteJSON(c, http.StatusOK, detail, err, writeInsightsError)
	}))
	routes.Get("/insights/sessions/{key}/report", common.Handle(func(c *common.Context) {
		key, ok := sessionKey(c)
		if !ok {
			return
		}
		report, err := store.Report(c.Request.Context(), key)
		common.WriteJSON(c, http.StatusOK, report, err, writeInsightsError)
	}))
	routes.Post("/insights/reviews", common.Handle(func(c *common.Context) {
		var input struct {
			SessionKey string `json:"sessionKey"`
			Model      string `json:"model"`
		}
		if err := common.BindJSON(c, &input); err != nil || input.SessionKey == "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "请提供 sessionKey"})
			return
		}
		task, err := service.QueueReview(c.Request.Context(), input.SessionKey, input.Model)
		common.WriteJSON(c, http.StatusAccepted, task, err, writeInsightsError)
	}))
	routes.Get("/insights/reviews", common.Handle(func(c *common.Context) {
		tasks, err := store.ReviewTasks(c.Request.Context())
		common.WriteJSON(c, http.StatusOK, map[string]any{"tasks": tasks}, err, writeInsightsError)
	}))
	routes.Delete("/insights/reviews/{taskId}", common.Handle(func(c *common.Context) {
		common.WriteJSON(c, http.StatusNoContent, nil, service.CancelReview(c.Request.Context(), c.Param("taskId")), writeInsightsError)
	}))
	routes.Get("/insights/profile", common.JSONQuery(store.Profile, writeInsightsError))
	routes.Post("/insights/profile", common.Handle(func(c *common.Context) {
		common.WriteJSON(c, http.StatusAccepted, map[string]any{"status": "pending"}, service.QueueProfile(c.Request.Context()), writeInsightsError)
	}))
}
