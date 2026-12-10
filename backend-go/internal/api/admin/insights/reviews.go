package insights

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/insights"
)

func writeInsightsError(c *gin.Context, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, insights.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, insights.ErrConflict), errors.Is(err, insights.ErrBusy), errors.Is(err, insights.ErrDailyLimit):
		status = http.StatusConflict
	case errors.Is(err, insights.ErrInvalidInput):
		status = http.StatusBadRequest
	}
	c.JSON(status, gin.H{"error": err.Error()})
}
func sessionKey(c *gin.Context) (string, bool) {
	data, err := base64.RawURLEncoding.DecodeString(c.Param("key"))
	if err != nil || len(data) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "会话 key 必须是 base64url"})
		return "", false
	}
	return string(data), true
}
func registerReviews(group *gin.RouterGroup, store *insights.Store, service *insights.Service) {
	routes := group.Group("/insights", common.NoStore)
	routes.GET("/sessions", func(c *gin.Context) {
		limit := 30
		if raw := c.Query("limit"); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "limit 无效"})
				return
			}
			limit = parsed
		}
		page, err := store.Sessions(c.Request.Context(), insights.SessionQuery{Cursor: c.Query("cursor"), Search: c.Query("search"), Filter: c.Query("filter"), Limit: limit})
		common.WriteJSON(c, http.StatusOK, page, err, writeInsightsError)
	})
	routes.HEAD("/sessions/:key", func(c *gin.Context) {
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
	})
	routes.GET("/sessions/:key", func(c *gin.Context) {
		key, ok := sessionKey(c)
		if !ok {
			return
		}
		detail, err := store.Session(c.Request.Context(), key, c.Query("filtered") == "1")
		common.WriteJSON(c, http.StatusOK, detail, err, writeInsightsError)
	})
	routes.GET("/sessions/:key/report", func(c *gin.Context) {
		key, ok := sessionKey(c)
		if !ok {
			return
		}
		report, err := store.Report(c.Request.Context(), key)
		common.WriteJSON(c, http.StatusOK, report, err, writeInsightsError)
	})
	routes.POST("/reviews", func(c *gin.Context) {
		var input struct {
			SessionKey string `json:"sessionKey"`
			Model      string `json:"model"`
		}
		if err := c.ShouldBindJSON(&input); err != nil || input.SessionKey == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请提供 sessionKey"})
			return
		}
		task, err := service.QueueReview(c.Request.Context(), input.SessionKey, input.Model)
		common.WriteJSON(c, http.StatusAccepted, task, err, writeInsightsError)
	})
	routes.GET("/reviews", func(c *gin.Context) {
		tasks, err := store.ReviewTasks(c.Request.Context())
		common.WriteJSON(c, http.StatusOK, gin.H{"tasks": tasks}, err, writeInsightsError)
	})
	routes.DELETE("/reviews/:taskId", func(c *gin.Context) {
		if err := service.CancelReview(c.Request.Context(), c.Param("taskId")); err != nil {
			writeInsightsError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	routes.GET("/profile", common.JSONQuery(store.Profile, writeInsightsError))
	routes.POST("/profile", func(c *gin.Context) {
		if err := service.QueueProfile(c.Request.Context()); err != nil {
			writeInsightsError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "pending"})
	})
}
