package channels

import (
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/circuit"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

// MappingTargetChannelDTO 模型映射"目标渠道"下拉的候选项。
type MappingTargetChannelDTO struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Index        int    `json:"index"`
	PoolID       string `json:"poolId"`
	ServiceType  string `json:"serviceType"`
	Status       string `json:"status"`
	CircuitState string `json:"circuitState"`
}

// ListMappingTargetChannels 返回同协议下可作为模型映射目标渠道的候选：
// 启用状态、配置了 API Key、熔断未处于 Open（HalfOpen 保留，选中时由许可正式占位）。
// 任意分组均可选；excludeId 用于排除源渠道自身。
//
// GET /api/{kind}/mapping-targets?excludeId=<渠道ID>
func ListMappingTargetChannels(cfgManager *config.ConfigManager, sch *scheduler.ChannelScheduler, kind scheduler.ChannelKind) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		excludeID := strings.TrimSpace(c.Query("excludeId"))
		upstreams, _, err := cfgManager.GetChannelConfig(string(kind))
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		circuits := sch.GetCircuitSnapshotForKind(kind)

		items := make([]MappingTargetChannelDTO, 0, len(upstreams))
		for index := range upstreams {
			up := &upstreams[index]
			if up.ID == "" || up.ID == excludeID || up.BuiltinProvider != "" {
				continue
			}
			if up.Status != config.ChannelStatusActive || !up.HasEnabledConnections() {
				continue
			}
			circuitState := circuit.StateClosed
			if snap, ok := circuits[index]; ok {
				circuitState = snap.State
			}
			if circuitState == circuit.StateOpen {
				continue
			}
			items = append(items, MappingTargetChannelDTO{
				ID:           up.ID,
				Name:         up.Name,
				Index:        index,
				PoolID:       up.PoolID,
				ServiceType:  up.ServiceType,
				Status:       up.Status,
				CircuitState: string(circuitState),
			})
		}
		c.JSON(http.StatusOK, map[string]any{"channels": items})
	})
}

// ListMappingTargetChannelModels 使用目标渠道自身的配置（服务端持有密钥，不回传前端）获取其模型列表。
// 取该渠道第一个 API Key 作为探测凭据。
//
// GET /api/{kind}/mapping-targets/:channelId/models
func ListMappingTargetChannelModels(cfgManager *config.ConfigManager, kind scheduler.ChannelKind) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		channelID := strings.TrimSpace(c.Param("channelId"))
		if channelID == "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "缺少目标渠道 ID"})
			return
		}
		located, found, err := cfgManager.FindChannelByIDForKind(string(kind), channelID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if !found {
			c.JSON(http.StatusNotFound, map[string]any{"error": "目标渠道不存在"})
			return
		}
		target := &located.Upstream
		if target.BuiltinProvider != "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "免费模型请在免费分组同步，不支持跨渠道映射"})
			return
		}
		if !target.HasEnabledConnections() {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "目标渠道没有可用 API 密钥"})
			return
		}

		writeDiscoveredModels(c, cfgManager, target, target.GetEnabledAPIKeys()[0])
	})
}
