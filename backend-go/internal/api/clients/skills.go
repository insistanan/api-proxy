package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func (api *SkillsAPI) List() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.List()
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) GetContent() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillReferenceRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 引用无效"})
			return
		}
		result, err := api.service.GetContent(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) GetLatestBackup() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillReferenceRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 引用无效"})
			return
		}
		result, err := api.service.GetLatestBackup(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) UpdateNote() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillNoteRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 备注请求无效"})
			return
		}
		result, err := api.service.UpdateNote(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) SetGroup() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillGroupRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 分组请求无效"})
			return
		}
		result, err := api.service.SetGroup(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) Consolidate() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.Consolidate()
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) Archive() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillReferenceRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 引用无效"})
			return
		}
		result, err := api.service.Archive(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) Import() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillImportRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 导入请求无效"})
			return
		}
		result, err := api.service.Import(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) Delete() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillReferenceRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 引用无效"})
			return
		}
		result, err := api.service.Delete(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) Copy() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillCopyRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 复制请求无效"})
			return
		}
		result, err := api.service.Copy(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) Toggle() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillToggleRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 开关请求无效"})
			return
		}
		result, err := api.service.Toggle(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) Sync() gin.HandlerFunc {
	return func(c *gin.Context) {
		result, err := api.service.Sync()
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}

func (api *SkillsAPI) Backup() gin.HandlerFunc {
	return func(c *gin.Context) {
		var req clients.SkillBackupRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(400, gin.H{"error": "Skill 备份请求无效"})
			return
		}
		result, err := api.service.Backup(req)
		if err != nil {
			respondClientOperationError(c, err)
			return
		}
		c.JSON(200, result)
	}
}
