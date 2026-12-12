package channels

import (
	"insistanan/api-proxy/internal/api/common"
	"net/http"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/management/channelcrud"
)

func ProbeUpstreamURL(cfg *config.ConfigManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			BaseURL            string `json:"baseUrl" binding:"required"`
			ProxyMode          string `json:"proxyMode"`
			ProxyURL           string `json:"proxyUrl"`
			InsecureSkipVerify bool   `json:"insecureSkipVerify"`
			HTTPVersion        string `json:"httpVersion"`
		}
		if !common.BindJSON(c, &req, "请提供有效的测速地址") {
			return
		}
		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
			BaseURL: req.BaseURL, ProxyMode: req.ProxyMode, ProxyURL: req.ProxyURL,
			InsecureSkipVerify: req.InsecureSkipVerify, HTTPVersion: req.HTTPVersion,
		}}
		result, err := channelcrud.ProbeURL(c.Request.Context(), cfg, upstream)
		if err != nil {
			status := http.StatusBadGateway
			if config.IsConfigError(err) {
				status = http.StatusBadRequest
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, result)
	}
}
