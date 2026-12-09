package system

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

// RegisterLoginRoutes 只公开初始化状态与一次性迁移；管理数据仍由管理鉴权保护。
func RegisterLoginRoutes(r gin.IRoutes, env *config.EnvConfig) {
	r.GET("/api/auth/status", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		current := env.Current()
		accessRequired, loginRequired := current.ProxyAccessKey == "", current.ProxyLoginKey == ""
		c.JSON(http.StatusOK, gin.H{"setupRequired": accessRequired || loginRequired, "accessKeyRequired": accessRequired, "loginKeyRequired": loginRequired})
	})
	r.POST("/api/auth/setup", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		var input struct {
			AccessKey string `json:"accessKey"`
			LoginKey  string `json:"loginKey"`
		}
		if err := c.ShouldBindJSON(&input); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请输入代理 API 密钥和浏览器控制台密码"})
			return
		}
		err := env.SetupLoginKey(input.AccessKey, input.LoginKey)
		if err == nil {
			c.JSON(http.StatusOK, gin.H{"configured": true})
			return
		}
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, config.ErrLoginSetupUnauthorized):
			status = http.StatusUnauthorized
		case errors.Is(err, config.ErrLoginKeyInvalid), errors.Is(err, config.ErrAccessKeyInvalid):
			status = http.StatusBadRequest
		case errors.Is(err, config.ErrLoginAlreadyConfigured):
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"error": err.Error(), "committed": atomicfile.IsCommitted(err)})
	})
}
