package common

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/proxycore"
)

func RequestLogEnv(c *gin.Context, env *config.EnvConfig) *config.EnvConfig {
	state := ProxyContext(c)
	defer HTTPContext(state)
	return proxycore.RequestLogEnv(state, env)
}
func ReadRequestBody(c *gin.Context, maxBodySize int64) ([]byte, error) {
	state := ProxyContext(c)
	defer HTTPContext(state)
	return proxycore.ReadRequestBody(state, maxBodySize)
}
func MarkRequestLogFirstToken(c *gin.Context) {
	state := ProxyContext(c)
	defer HTTPContext(state)
	proxycore.MarkRequestLogFirstToken(state)
}
