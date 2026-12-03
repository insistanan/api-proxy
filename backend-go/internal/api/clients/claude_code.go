package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func GetClaudeCodeSettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := clients.GetClaudeCodeSettings()
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, result)
	}
}

func SaveClaudeCodeSettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SaveClaudeCodeSettingsRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Claude Code 配置请求无效"})
			return
		}
		path, err := clients.SaveClaudeCodeSettings(req)
		if err != nil {
			respondClientFileError(c, err)
			return
		}
		c.JSON(200, gin.H{"success": true, "path": path})
	}
}
