// 渠道级熔断器查询与手动重置 API（internal/orchestration/circuit 的 HTTP 出口）。
package channels

import (
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

// GetCircuitBreakers 返回全部渠道熔断器快照。
// 可选查询参数 kind 按渠道协议筛选。
func GetCircuitBreakers(sch *scheduler.ChannelScheduler) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		entries := sch.CircuitManagerSnapshotForKind(c.Query("kind"))
		c.JSON(http.StatusOK, map[string]any{"entries": entries})
	})
}

// ResetCircuitBreaker 手动重置指定渠道的熔断器。
// body: {"kind": "messages", "channelIndex": 0}
func ResetCircuitBreaker(sch *scheduler.ChannelScheduler) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var body struct {
			Kind         string `json:"kind"`
			ChannelIndex *int   `json:"channelIndex"`
		}
		if err := common.BindJSON(c, &body); err != nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "请求体必须是 {kind, channelIndex} JSON", "detail": err.Error()})
			return
		}
		if body.ChannelIndex == nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "channelIndex 必须提供"})
			return
		}
		if body.Kind == "" || *body.ChannelIndex < 0 {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "kind 不能为空且 channelIndex 不能小于 0"})
			return
		}
		if !sch.ResetCircuitBreaker(body.Kind, *body.ChannelIndex) {
			c.JSON(http.StatusNotFound, map[string]any{
				"error":        "该渠道没有熔断记录（未熔断或不存在）",
				"kind":         body.Kind,
				"channelIndex": *body.ChannelIndex,
			})
			return
		}
		c.JSON(http.StatusOK, map[string]any{
			"reset":        true,
			"kind":         body.Kind,
			"channelIndex": *body.ChannelIndex,
		})
	})
}
