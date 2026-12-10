package clients

import (
	"context"
	"strconv"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients/history"
)

// RegisterLocalHistory 与网关对话接口分开，浏览器只能提交扫描得到的会话键。
func RegisterLocalHistory(group *gin.RouterGroup, service *history.Service) {
	routes := group.Group("/local-sessions", common.NoStore)
	routes.POST("/:key/delete-preview", common.JSONHandler(200, func(c *gin.Context) (history.DeletePreview, error) {
		return service.PreviewDelete(c.Request.Context(), c.Param("key"))
	}, historyConflict))
	routes.DELETE("/:key", historyDeleteToken("删除确认参数无效", service.Delete))
	routes.POST("/restore", historyDeleteToken("恢复参数无效", func(ctx context.Context, _, token string) (history.DeleteResult, error) {
		return service.UndoDelete(ctx, token)
	}))
	routes.GET("/:key/search", func(c *gin.Context) {
		matches, truncated, revision, err := service.Search(c.Request.Context(), c.Param("key"), c.Query("q"))
		common.WriteJSON(c, 200, gin.H{"matches": matches, "truncated": truncated, "revision": revision}, err, historyBadRequest)
	})
	routes.GET("", func(c *gin.Context) {
		offset, offsetErr := strconv.Atoi(c.DefaultQuery("offset", "0"))
		limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "50"))
		if offsetErr != nil || limitErr != nil {
			c.JSON(400, gin.H{"error": "会话分页参数无效"})
			return
		}
		result, err := service.Query(c.Request.Context(), c.Query("agent"), c.Query("q"), c.Query("project"), offset, limit, c.Query("refresh") == "true")
		common.WriteJSON(c, 200, result, err, historyBadRequest)
	})
	routes.GET("/:key/messages", func(c *gin.Context) {
		offset, err := strconv.Atoi(c.DefaultQuery("offset", "-1"))
		if err != nil || offset < -1 {
			c.JSON(400, gin.H{"error": "消息偏移无效"})
			return
		}
		limit, err := strconv.Atoi(c.DefaultQuery("limit", "60"))
		if err != nil || limit < 1 || limit > 100 {
			c.JSON(400, gin.H{"error": "每页消息数必须在 1–100 之间"})
			return
		}
		result, err := service.Page(c.Request.Context(), c.Param("key"), c.Query("revision"), offset, limit)
		common.WriteJSON(c, 200, result, err, historyConflict)
	})
	routes.GET("/:key/content", func(c *gin.Context) {
		values := make([]int, 4)
		for index, name := range []string{"message", "block", "offset", "limit"} {
			fallback := "0"
			if name == "limit" {
				fallback = "131072"
			}
			value, err := strconv.Atoi(c.DefaultQuery(name, fallback))
			if err != nil || value < 0 {
				c.JSON(400, gin.H{"error": "内容位置无效"})
				return
			}
			values[index] = value
		}
		if values[3] < 1 || values[3] > 131072 {
			c.JSON(400, gin.H{"error": "单次最多读取 131072 个字符"})
			return
		}
		text, total, err := service.Content(c.Request.Context(), c.Param("key"), c.Query("revision"), values[0], values[1], values[2], values[3])
		common.WriteJSON(c, 200, gin.H{"text": text, "total": total}, err, historyConflict)
	})
}

func historyBadRequest(c *gin.Context, err error) {
	c.JSON(400, gin.H{"error": err.Error()})
}

func historyConflict(c *gin.Context, err error) {
	c.JSON(409, gin.H{"error": err.Error()})
}

func historyDeleteToken(invalid string, change func(context.Context, string, string) (history.DeleteResult, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		var request struct {
			Token string `json:"token"`
		}
		if err := c.ShouldBindJSON(&request); err != nil || request.Token == "" {
			c.JSON(400, gin.H{"error": invalid})
			return
		}
		result, err := change(c.Request.Context(), c.Param("key"), request.Token)
		if err != nil {
			c.JSON(409, gin.H{"error": err.Error(), "backup": result.Backup, "committed": result.Committed})
			return
		}
		c.JSON(200, result)
	}
}
