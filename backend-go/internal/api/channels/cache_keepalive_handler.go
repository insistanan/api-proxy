package channels

import (
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/cachekeepalive"
)

func GetCacheKeepalive(cfg *config.ConfigManager, manager *cachekeepalive.Manager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		channel := resolveKeepaliveChannel(c, cfg, manager)
		if channel == nil {
			return
		}
		c.JSON(http.StatusOK, map[string]any{
			"paused":             channel.CacheKeepalivePaused,
			"sessions":           manager.Status(channel.ID),
			"capacityRejections": manager.CapacityRejections(),
		})
	})
}

func StopCacheKeepalive(cfg *config.ConfigManager, manager *cachekeepalive.Manager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		channel := resolveKeepaliveChannel(c, cfg, manager)
		if channel == nil {
			return
		}
		var input struct {
			SessionID string `json:"sessionId"`
		}
		if !common.BindJSONOrError(c, &input, "停止保活参数无效") {
			return
		}
		c.JSON(http.StatusOK, map[string]any{"stopped": manager.StopChannel(channel.ID, input.SessionID)})
	})
}

func resolveKeepaliveChannel(c *common.Context, cfg *config.ConfigManager, manager *cachekeepalive.Manager) *config.UpstreamConfig {
	if manager == nil {
		c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "缓存保活服务未初始化"})
		return nil
	}
	located, ok := cfg.FindChannelByID(c.Param("id"))
	if !ok || located.Upstream.Status == config.ChannelStatusDeleted {
		c.JSON(http.StatusNotFound, map[string]any{"error": "渠道不存在"})
		return nil
	}
	return &located.Upstream
}
