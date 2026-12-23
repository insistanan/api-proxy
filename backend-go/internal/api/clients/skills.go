package clients

import (
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
)

func RegisterSkillsRoutes(api common.Router, service *clients.SkillsAPI) {
	api.Get("/skills", readClientData(service.List, respondClientOperationError))
	api.Post("/skills/content", requestOperation("Skill 引用无效", service.GetContent))
	api.Post("/skills/backup/latest", requestOperation("Skill 引用无效", service.GetLatestBackup))
	api.Post("/skills/note", requestOperation("Skill 备注请求无效", service.UpdateNote))
	api.Post("/skills/group", requestOperation("Skill 分组请求无效", service.SetGroup))
	api.Post("/skills/consolidate", readClientData(service.Consolidate, respondClientOperationError))
	api.Post("/skills/archive", requestOperation("Skill 引用无效", service.Archive))
	api.Post("/skills/import", requestOperation("Skill 导入请求无效", service.Import))
	api.Get("/skills/search", readOperation(func(c *common.Context) (any, error) {
		return service.Search(c.Request.Context(), c.Query("q"))
	}))
	api.Post("/skills/remote/inspect", contextOperation("远程 Skill 请求无效", service.InspectRemote))
	api.Post("/skills/remote/install", requestOperation("远程 Skill 安装请求无效", service.InstallRemote))
	api.Post("/skills/updates/check", readOperation(func(c *common.Context) (any, error) {
		return service.CheckUpdates(c.Request.Context())
	}))
	api.Post("/skills/updates/apply", contextOperation("更新需要有效的 Skill 名称、预览版本和修订号", service.ApplyUpdate))
	api.Post("/skills/copy", requestOperation("Skill 复制请求无效", service.Copy))
	api.Post("/skills/toggle", requestOperation("Skill 开关请求无效", service.Toggle))
	api.Post("/skills/sync", readClientData(service.Sync, respondClientOperationError))
	api.Delete("/skills", requestOperation("Skill 引用无效", service.Delete))
	api.Post("/skills/backup", requestOperation("Skill 备份请求无效", service.Backup))
}
