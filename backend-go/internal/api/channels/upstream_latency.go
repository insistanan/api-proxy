package channels

import (
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/channelcrud"
)

func ProbeUpstreamURL(cfg *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var req struct {
			BaseURL            string `json:"baseUrl"`
			ProxyMode          string `json:"proxyMode"`
			ProxyURL           string `json:"proxyUrl"`
			InsecureSkipVerify bool   `json:"insecureSkipVerify"`
		}
		if common.BindJSON(c, &req) != nil || req.BaseURL == "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "请提供有效的测速地址"})
			return
		}
		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
			BaseURL: req.BaseURL, ProxyMode: req.ProxyMode, ProxyURL: req.ProxyURL,
			InsecureSkipVerify: req.InsecureSkipVerify,
		}}
		result, err := channelcrud.ProbeURL(c.Request.Context(), cfg, upstream)
		if err != nil {
			status := http.StatusBadGateway
			if config.IsConfigError(err) {
				status = http.StatusBadRequest
			}
			c.JSON(status, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, result)
	})
}
