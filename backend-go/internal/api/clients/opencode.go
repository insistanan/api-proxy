package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func GetOpenCodeConfig() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := clients.GetOpenCodeConfig()
		if err != nil {
			c.JSON(500, gin.H{"error": err.Error()})
			return
		}
		c.JSON(200, result)
	}
}

func SaveOpenCodeConfig() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SaveOpenCodeConfigRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "OpenCode 配置请求无效"})
			return
		}
		path, revision, err := clients.SaveOpenCodeConfig(req)
		if err != nil {
			respondClientFileError(c, err)
			return
		}
		c.JSON(200, gin.H{"success": true, "path": path, "revision": revision})
	}
}
