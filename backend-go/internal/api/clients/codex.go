package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func GetCodexSettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := clients.GetCodexSettings(c.Request.Context())
		if err != nil {
			respondClientReadError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func SaveCodexSettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SaveCodexSettingsRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "GPT 配置请求无效"})
			return
		}
		configPath, authPath, err := clients.SaveCodexSettings(req)
		if err != nil {
			respondClientFileError(c, err)
			return
		}
		c.JSON(200, gin.H{"success": true, "configPath": configPath, "authPath": authPath})
	}
}
