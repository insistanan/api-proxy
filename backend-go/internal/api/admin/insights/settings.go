package insights

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
)

// Register 将设置接口挂在已有管理鉴权的路由组下。
func Register(group *gin.RouterGroup, manager *config.ConfigManager) {
	group.GET("/insights/settings", GetSettings(manager))
	group.PUT("/insights/settings", UpdateSettings(manager))
}

func GetSettings(manager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, manager.GetInsightsSettings())
	}
}

func UpdateSettings(manager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var settings config.InsightsSettings
		if err := c.ShouldBindJSON(&settings); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的对话复盘设置: " + err.Error()})
			return
		}
		if err := manager.UpdateInsightsSettings(settings); err != nil {
			common.WriteSaveError(c, "保存对话复盘设置失败", err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, manager.GetInsightsSettings())
	}
}
