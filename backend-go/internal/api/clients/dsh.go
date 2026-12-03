package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func GetDSHSettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := clients.GetDSHSettings()
		if err != nil {
			respondClientReadError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func SaveDSHSettings() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SaveDSHSettingsRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "DSH 配置请求无效"})
			return
		}
		path, credentialsPath, err := clients.SaveDSHSettings(req)
		if err != nil {
			respondClientFileError(c, err)
			return
		}
		c.JSON(200, gin.H{"success": true, "path": path, "credentialsPath": credentialsPath})
	}
}
