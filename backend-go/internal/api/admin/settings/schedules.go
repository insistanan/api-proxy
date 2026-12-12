package settings

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"net/http"
)

func GetSchedules(manager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, manager.GetScheduleConfig())
	}
}

func UpdateSchedules(manager *config.ConfigManager, wake func()) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input config.ScheduleConfig
		if !common.BindJSON(c, &input, "无效的定时配置") {
			return
		}
		if err := manager.UpdateScheduleConfig(input); err != nil {
			common.WriteSaveError(c, "保存定时配置失败", err)
			return
		}
		wake()
		c.JSON(http.StatusOK, manager.GetScheduleConfig())
	}
}
