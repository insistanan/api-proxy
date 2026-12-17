package insights

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/insights"
)

// Register 将复盘与群聊管理接口挂在已有管理鉴权的路由组下。
func Register(group *gin.RouterGroup, manager *config.ConfigManager, store *insights.Store, extractor *insights.Extractor, service *insights.Service) {
	registerReviews(group, store, service)
	registerChat(group, manager, store, service)
	group.GET("/insights/status", getStatus(store, extractor))
	group.GET("/insights/settings", GetSettings(manager))
	group.PUT("/insights/settings", UpdateSettings(manager, service.Wake))
	group.POST("/insights/materials/clear", clearHandler(store, false))
	group.POST("/insights/chat/clear", clearHandler(store, true))
}

func GetSettings(manager *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, manager.GetInsightsSettings())
	}
}

// UpdateSettings 保存设置后立即唤醒后台循环，让开关与模型变更马上生效。
func UpdateSettings(manager *config.ConfigManager, wake func()) gin.HandlerFunc {
	return func(c *gin.Context) {
		var settings config.InsightsSettings
		if err := c.ShouldBindJSON(&settings); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的对话复盘设置: " + err.Error()})
			return
		}
		if err := manager.UpdateInsightsSettings(settings); err != nil {
			// 配置已替换并发布新快照时先唤醒后台循环，再向调用方保留收尾错误与 committed 标识。
			if config.IsCommittedError(err) && wake != nil {
				wake()
			}
			common.WriteSaveError(c, "保存对话复盘设置失败", err)
			return
		}
		if wake != nil {
			wake()
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, manager.GetInsightsSettings())
	}
}
