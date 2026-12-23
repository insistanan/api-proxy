package channels

import (
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func GetChannelPools(cfgManager *config.ConfigManager, kind string) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		c.JSON(http.StatusOK, map[string]any{"pools": cfgManager.GetChannelPools(kind)})
	})
}

func CreateChannelPool(cfgManager *config.ConfigManager, kind string) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var pool config.ChannelPool
		if err := common.BindJSON(c, &pool); err != nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		created, err := cfgManager.CreateChannelPool(kind, pool)
		if err != nil {
			common.WriteSaveError(c, "创建渠道分组失败", err)
			return
		}
		c.JSON(http.StatusCreated, map[string]any{"pool": created})
	})
}

func UpdateChannelPool(cfgManager *config.ConfigManager, kind string) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		id := strings.TrimSpace(c.Param("id"))
		var update config.ChannelPoolUpdate
		if id == "" || common.BindJSON(c, &update) != nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的分组配置"})
			return
		}
		if err := cfgManager.UpdateChannelPool(kind, id, update); err != nil {
			common.WriteSaveError(c, "更新渠道分组失败", err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}

func DeleteChannelPool(cfgManager *config.ConfigManager, sch *scheduler.ChannelScheduler, kind string) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		removed, err := cfgManager.DeleteChannelPoolWithChannels(kind, strings.TrimSpace(c.Param("id")))
		if sch != nil && (err == nil || config.IsCommittedError(err)) {
			for _, channel := range removed {
				sch.DeleteChannelMetrics(&channel.Upstream, channel.Index, scheduler.ChannelKind(kind))
				sch.GetTraceAffinityManager().RemoveByChannelForKind(kind, channel.Index)
			}
		}
		if err != nil {
			common.WriteSaveError(c, "删除渠道分组失败", err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}

func SaveChannelPoolLayout(cfgManager *config.ConfigManager, kind string) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var request struct {
			Pools []config.ChannelPoolLayout `json:"pools"`
		}
		if !common.BindJSONOrError(c, &request, "无效的分组布局") {
			return
		}
		if err := cfgManager.SaveChannelPoolLayout(kind, request.Pools); err != nil {
			common.WriteSaveError(c, "保存分组布局失败", err)
			return
		}
		c.Status(http.StatusNoContent)
	})
}
