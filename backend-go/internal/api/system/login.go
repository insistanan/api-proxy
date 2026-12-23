package system

import (
	"errors"
	"net/http"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/atomicfile"
)

// RegisterLoginRoutes 只公开初始化状态与一次性迁移；管理数据仍由管理鉴权保护。
// onSetupSuccess 可选回调在密钥初始化提交成功后触发（如同步本机内置技能连接文件）。
func RegisterLoginRoutes(r common.Router, env *config.EnvConfig, onSetupSuccess ...func()) {
	r.Get("/auth/status", common.Handle(func(c *common.Context) {
		common.NoStore(c)
		current := env.Current()
		accessRequired, loginRequired := current.ProxyAccessKey == "", current.ProxyLoginKey == ""
		c.JSON(http.StatusOK, map[string]any{"setupRequired": accessRequired || loginRequired, "accessKeyRequired": accessRequired, "loginKeyRequired": loginRequired})
	}))
	r.Post("/auth/setup", common.Handle(func(c *common.Context) {
		common.NoStore(c)
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
		var input struct {
			AccessKey string `json:"accessKey"`
			LoginKey  string `json:"loginKey"`
		}
		if !common.BindJSONOrError(c, &input, "请输入代理 API 密钥和浏览器控制台密码") {
			return
		}
		err := env.SetupLoginKey(input.AccessKey, input.LoginKey)
		if err == nil {
			for _, fn := range onSetupSuccess {
				if fn != nil {
					fn()
				}
			}
			c.JSON(http.StatusOK, map[string]any{"configured": true})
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
		c.JSON(status, map[string]any{"error": err.Error(), "committed": atomicfile.IsCommitted(err)})
	}))
}
