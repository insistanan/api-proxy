package clients

import (
	"strconv"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients/history"
)

// RegisterLocalHistory 与网关对话接口分开，浏览器只能提交扫描得到的会话键。
func RegisterLocalHistory(group *gin.RouterGroup, service *history.Service) {
	group.POST("/local-sessions/:key/delete-preview", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		result, err := service.PreviewDelete(c.Request.Context(), c.Param("key"))
		if err != nil {
			c.JSON(409, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, result)
	})
	group.DELETE("/local-sessions/:key", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var request struct {
			Token string `json:"token"`
		}
		if err := c.ShouldBindJSON(&request); err != nil || request.Token == "" {
			c.JSON(400, gin.H{"error": "删除确认参数无效"})
			return
		}
		result, err := service.Delete(c.Request.Context(), c.Param("key"), request.Token)
		if err != nil {
			c.JSON(409, gin.H{"error": err.Error(), "backup": result.Backup, "committed": result.Committed})
			return
		}
		c.JSON(200, result)
	})
	group.POST("/local-sessions/restore", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		var request struct {
			Token string `json:"token"`
		}
		if err := c.ShouldBindJSON(&request); err != nil || request.Token == "" {
			c.JSON(400, gin.H{"error": "恢复参数无效"})
			return
		}
		result, err := service.UndoDelete(c.Request.Context(), request.Token)
		if err != nil {
			c.JSON(409, gin.H{"error": err.Error(), "backup": result.Backup, "committed": result.Committed})
			return
		}
		c.JSON(200, result)
	})
	group.GET("/local-sessions/:key/search", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		matches, truncated, revision, err := service.Search(c.Request.Context(), c.Param("key"), c.Query("q"))
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, gin.H{"matches": matches, "truncated": truncated, "revision": revision})
	})
	group.GET("/local-sessions", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		offset, offsetErr := strconv.Atoi(c.DefaultQuery("offset", "0"))
		limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "50"))
		if offsetErr != nil || limitErr != nil {
			c.JSON(400, gin.H{"error": "会话分页参数无效"})
			return
		}
		result, err := service.Query(c.Request.Context(), c.Query("agent"), c.Query("q"), c.Query("project"), offset, limit, c.Query("refresh") == "true")
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, result)
	})
	group.GET("/local-sessions/:key/messages", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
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
		if err != nil {
			c.JSON(409, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, result)
	})
	group.GET("/local-sessions/:key/content", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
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
		if err != nil {
			c.JSON(409, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, gin.H{"text": text, "total": total})
	})
}
