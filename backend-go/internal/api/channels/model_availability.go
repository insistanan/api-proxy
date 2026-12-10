package channels

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
	"insistanan/api-proxy/internal/storage/logger"
)

// GetModelAvailability 使用配置快照过滤已移除的 Key/URL，旧日志不会按渠道序号重新归属。
func GetModelAvailability(store *logger.Store, cfgManager *config.ConfigManager, tests *modelcatalog.TestStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		if store == nil || cfgManager == nil || tests == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "可用性观测存储或配置未初始化"})
			return
		}
		kind := c.Query("type")
		upstreams, _, err := cfgManager.GetChannelConfig(kind)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "无效的渠道协议类型"})
			return
		}
		now := time.Now()
		ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
		defer cancel()
		aggregates, err := store.QueryAvailability(ctx, kind, now)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		records, err := tests.List(ctx, kind)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		rows := modelRowsWithTests(upstreams, aggregates, cfgManager.UpstreamCooldowns(), records, now)
		c.JSON(http.StatusOK, gin.H{"rows": rows, "generatedAt": now.UnixMilli(), "minSamples": availability.MinSamples})
	}
}
