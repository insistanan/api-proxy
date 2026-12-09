package insights

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/safety/llmgate"
)

func registerChat(group *gin.RouterGroup, manager *config.ConfigManager, store *insights.Store, service *insights.Service) {
	ready := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
	}
	routes := group.Group("/insights/chat", ready)
	routes.GET("/route-options", func(c *gin.Context) {
		options, err := (&llmgate.Caller{CfgManager: manager}).TextChannelOptions(c.Request.Context())
		if err != nil {
			writeInsightsError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"options": options})
	})
	routes.GET("/messages", func(c *gin.Context) {
		q := insights.MessageQuery{Limit: 50}
		for key, target := range map[string]*int64{"after": &q.After, "before": &q.Before} {
			if raw := c.Query(key); raw != "" {
				n, err := strconv.ParseInt(raw, 10, 64)
				if err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": key + " 无效"})
					return
				}
				*target = n
			}
		}
		if raw := c.Query("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "limit 无效"})
				return
			}
			q.Limit = n
		}
		messages, err := store.Messages(c.Request.Context(), q, time.Now())
		if err != nil {
			writeInsightsError(c, err)
			return
		}
		// 客户端持有绘图占位时带 refresh=1，同时返回最近消息以替换同 ID 的占位；after 游标只返回新增内容。
		updates := []insights.ChatMessage{}
		if q.After > 0 && c.Query("refresh") == "1" {
			updates, err = store.Messages(c.Request.Context(), insights.MessageQuery{Limit: 30}, time.Now())
			if err != nil {
				writeInsightsError(c, err)
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"messages": messages, "updates": updates})
	})
	routes.GET("/members", func(c *gin.Context) {
		members, err := store.Members(c.Request.Context())
		if err != nil {
			writeInsightsError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"members": members})
	})
	routes.PUT("/members/:key", func(c *gin.Context) {
		var edit insights.MemberEdit
		if err := c.ShouldBindJSON(&edit); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "成员资料无效"})
			return
		}
		if edit.Routing != nil {
			if err := edit.Routing.Validate(manager); err != nil {
				writeInsightsError(c, err)
				return
			}
		}
		if err := service.UpdateMember(c.Request.Context(), c.Param("key"), edit); err != nil {
			writeInsightsError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	})
	routes.POST("/members/:key/avatar", func(c *gin.Context) {
		if err := service.QueueAvatar(c.Request.Context(), c.Param("key")); err != nil {
			writeInsightsError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "pending"})
	})
	routes.GET("/media/:id", func(c *gin.Context) {
		image, err := store.Media(c.Request.Context(), c.Param("id"))
		if err != nil {
			writeInsightsError(c, err)
			return
		}
		c.Header("Cache-Control", "private, max-age=86400, immutable")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, image.MIME, image.Data)
	})
	routes.POST("/rounds", func(c *gin.Context) {
		round, err := service.QueueRound(c.Request.Context())
		if err != nil {
			if errors.Is(err, insights.ErrConflict) {
				c.JSON(http.StatusConflict, gin.H{"error": "大家正在聊"})
				return
			}
			writeInsightsError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, round)
	})
	routes.GET("/jobs", func(c *gin.Context) {
		jobs, err := store.Jobs(c.Request.Context())
		if err != nil {
			writeInsightsError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"jobs": jobs})
	})
	routes.POST("/jobs/:id/retry", func(c *gin.Context) {
		if err := service.RetryJob(c.Request.Context(), c.Param("id")); err != nil {
			writeInsightsError(c, err)
			return
		}
		c.JSON(http.StatusAccepted, gin.H{"status": "pending"})
	})
}
