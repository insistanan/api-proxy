package settings

import (
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
)

func GetSchedules(manager *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		common.NoStore(c)
		c.JSON(http.StatusOK, manager.GetScheduleConfig())
	})
}

func UpdateSchedules(manager *config.ConfigManager, wake func()) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var input config.ScheduleConfig
		if !common.BindJSONOrError(c, &input, "无效的定时配置") {
			return
		}
		if err := manager.UpdateScheduleConfig(input); err != nil {
			common.WriteSaveError(c, "保存定时配置失败", err)
			return
		}
		wake()
		c.JSON(http.StatusOK, manager.GetScheduleConfig())
	})
}
