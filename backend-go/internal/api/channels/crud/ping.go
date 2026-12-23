package channelcrud

import (
	"net/http"
	"strconv"

	"insistanan/api-proxy/internal/api/common"
)

func (h *Handlers) PingChannel(c *common.Context) {
	index, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, map[string]any{"error": "无效的渠道 ID"})
		return
	}
	result, err := h.probe.PingChannel(c.Request.Context(), index)
	if err != nil {
		respondConfigError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

func (h *Handlers) PingAllChannels(c *common.Context) {
	result, err := h.probe.PingAllChannels(c.Request.Context())
	if err != nil {
		if c.Request.Context().Err() != nil {
			c.JSON(http.StatusRequestTimeout, map[string]any{"error": "渠道探测已取消"})
			return
		}
		respondConfigError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}
