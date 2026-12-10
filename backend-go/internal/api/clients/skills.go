package clients

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/clients"
)

func RegisterSkillsRoutes(api *gin.RouterGroup, service *clients.SkillsAPI) {
	group := api.Group("/skills")
	group.GET("", readClientData(service.List, respondClientOperationError))
	group.POST("/content", requestOperation("Skill 引用无效", service.GetContent))
	group.POST("/backup/latest", requestOperation("Skill 引用无效", service.GetLatestBackup))
	group.POST("/note", requestOperation("Skill 备注请求无效", service.UpdateNote))
	group.POST("/group", requestOperation("Skill 分组请求无效", service.SetGroup))
	group.POST("/consolidate", readClientData(service.Consolidate, respondClientOperationError))
	group.POST("/archive", requestOperation("Skill 引用无效", service.Archive))
	group.POST("/import", requestOperation("Skill 导入请求无效", service.Import))
	group.GET("/search", readOperation(func(c *gin.Context) (any, error) {
		return service.Search(c.Request.Context(), c.Query("q"))
	}))
	group.POST("/remote/inspect", contextOperation("远程 Skill 请求无效", service.InspectRemote))
	group.POST("/remote/install", requestOperation("远程 Skill 安装请求无效", service.InstallRemote))
	group.POST("/updates/check", readOperation(func(c *gin.Context) (any, error) {
		return service.CheckUpdates(c.Request.Context())
	}))
	group.POST("/updates/apply", contextOperation("更新需要有效的 Skill 名称、预览版本和修订号", service.ApplyUpdate))
	group.POST("/copy", requestOperation("Skill 复制请求无效", service.Copy))
	group.POST("/toggle", requestOperation("Skill 开关请求无效", service.Toggle))
	group.POST("/sync", readClientData(service.Sync, respondClientOperationError))
	group.DELETE("", requestOperation("Skill 引用无效", service.Delete))
	group.POST("/backup", requestOperation("Skill 备份请求无效", service.Backup))
}
