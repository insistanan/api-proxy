package channels

import (
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/modelcatalog"
)

// DiscoverUpstreamModels 通过服务端网络栈获取指定渠道的模型列表。
func DiscoverUpstreamModels(cfgManager *config.ConfigManager) http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		var req struct {
			BaseURL            string   `json:"baseUrl"`
			BaseURLs           []string `json:"baseUrls"`
			APIKey             string   `json:"apiKey"`
			ServiceType        string   `json:"serviceType"`
			ChannelType        string   `json:"channelType"`
			ClientIdentityMode string   `json:"clientIdentityMode"`
			InsecureSkipVerify bool     `json:"insecureSkipVerify"`
			ProxyMode          string   `json:"proxyMode"`
			ProxyURL           string   `json:"proxyUrl"`
		}
		if common.BindJSON(c, &req) != nil || strings.TrimSpace(req.BaseURL) == "" {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "请提供有效的上游地址"})
			return
		}
		identity := strings.TrimSpace(req.ClientIdentityMode)
		if !config.IsClientIdentityMode(identity) {
			c.JSON(http.StatusBadRequest, map[string]any{"error": "客户端身份模式无效"})
			return
		}

		upstream := config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
			Name: "模型发现", BaseURL: strings.TrimSpace(req.BaseURL), BaseURLs: req.BaseURLs, ServiceType: strings.TrimSpace(req.ServiceType),
			ClientIdentityMode: identity,
			InsecureSkipVerify: req.InsecureSkipVerify, ProxyMode: req.ProxyMode, ProxyURL: req.ProxyURL,
		}}
		if err := cfgManager.BindClientIdentity(&upstream, req.ChannelType); err != nil {
			c.JSON(http.StatusBadRequest, map[string]string{"error": "请指定有效的渠道入口协议"})
			return
		}
		writeDiscoveredModels(c, cfgManager, &upstream, strings.TrimSpace(req.APIKey))
	})
}

func writeDiscoveredModels(c *common.Context, cfg *config.ConfigManager, upstream *config.UpstreamConfig, apiKey string) {
	response, err := modelcatalog.DiscoverUpstreamModels(c.Request.Context(), cfg, upstream, apiKey)
	if err != nil {
		status := http.StatusBadGateway
		if config.IsConfigError(err) {
			status = http.StatusBadRequest
		}
		c.JSON(status, map[string]any{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, response)
}
