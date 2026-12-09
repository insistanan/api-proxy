package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func GetAntigravitySettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := clients.GetAntigravitySettings()
		if err != nil {
			respondClientReadError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func SaveAntigravitySettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SaveAntigravitySettingsRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Antigravity 配置请求无效"})
			return
		}
		path, err := clients.SaveAntigravitySettings(req)
		if err != nil {
			respondClientFileError(c, err)
			return
		}
		c.JSON(200, gin.H{"success": true, "path": path})
	}
}
