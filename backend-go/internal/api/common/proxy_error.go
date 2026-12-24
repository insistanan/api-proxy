package common

import (
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/proxycore"
)

// WriteProxyError 按入口协议的错误信封写出网关自身产生的错误。
// 不用于改写上游原始错误体；上游拒绝时仍应透传其错误响应。
func WriteProxyError(c *Context, kind scheduler.ChannelKind, status int, code, message string) {
	c.JSON(status, proxycore.ProxyErrorBody(kind, status, code, message))
}
