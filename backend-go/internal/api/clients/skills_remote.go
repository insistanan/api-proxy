package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func (api *SkillsAPI) Search() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.Search(c.Request.Context(), c.Query("q"))
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) InspectRemote() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.RemoteSkillRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "远程 Skill 请求无效"})
			return
		}
		result, err := api.service.InspectRemote(c.Request.Context(), req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) InstallRemote() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.RemoteSkillInstallRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "远程 Skill 安装请求无效"})
			return
		}
		result, err := api.service.InstallRemote(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}
