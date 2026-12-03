package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func (api *SkillsAPI) CheckUpdates() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.CheckUpdates(c.Request.Context())
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) ApplyUpdate() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.ApplySkillUpdateRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "更新需要有效的 Skill 名称、预览版本和修订号"})
			return
		}
		result, err := api.service.ApplyUpdate(c.Request.Context(), req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}
