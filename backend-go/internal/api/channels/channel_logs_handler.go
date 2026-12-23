package channels

import (
	"net/http"
	"strconv"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

func GetChannelLogs(store *metrics.ChannelLogStore, cfgManager *config.ConfigManager, kind scheduler.ChannelKind) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		channelID, err := strconv.Atoi(c.Param("id"))
		if err != nil || channelID < 0 {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "invalid channel id"})
			return
		}

		channelName, ok := getChannelName(cfgManager, kind, channelID)
		if !ok {
			c.JSON(http.StatusNotFound, map[string]any{"error": "channel not found"})
			return
		}

		if store == nil {
			c.JSON(http.StatusServiceUnavailable, map[string]any{"error": "channel log store is not initialized"})
			return
		}
		c.JSON(http.StatusOK, map[string]any{
			"channelIndex": channelID,
			"channelName":  channelName,
			"logs":         store.Get(channelID),
		})
	})
}

func getChannelName(cfgManager *config.ConfigManager, kind scheduler.ChannelKind, channelID int) (string, bool) {
	if cfgManager == nil {
		return "", false
	}

	upstream, err := cfgManager.GetChannelAtIndex(string(kind), channelID)
	if err != nil || upstream == nil {
		return "", false
	}
	return upstream.Name, true
}
