package clients

import (
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/clients"
)

// GetToolVersion 解析工具名与刷新选项，版本探测及缓存由客户端服务维护。
func GetToolVersion() http.HandlerFunc {
	return common.Handle(func(c *common.Context) {
		result, err := clients.GetToolVersion(c.Request.Context(), c.Param("tool"), c.Query("force") == "true")
		if err != nil {
			c.JSON(http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, result)
	})
}
