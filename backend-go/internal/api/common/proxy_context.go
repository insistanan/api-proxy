package common

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/proxycore"
	"net/http"
)

type proxyResponse struct{ c *gin.Context }

// BindProxyServices 将应用拥有的依赖直接绑定到请求编排，覆盖普通与 compact 入口。
func BindProxyServices(services proxycore.Services) gin.HandlerFunc {
	return func(c *gin.Context) {
		RequestState(c).Services = services
		c.Next()
	}
}

func (r proxyResponse) JSON(status int, body any) { r.c.JSON(status, body) }
func (r proxyResponse) Data(status int, contentType string, body []byte) {
	r.c.Data(status, contentType, body)
}
func (r proxyResponse) Header(key, value string) { r.c.Header(key, value) }
func (r proxyResponse) Status() int              { return r.c.Writer.Status() }
func (r proxyResponse) Written() bool            { return r.c.Writer.Written() }
func (r proxyResponse) SafetyError(err error, stream, hook bool) error {
	if !stream {
		return WriteAttachedContentSafetyError(r.c, err)
	}
	if hook {
		return WriteAttachedStreamHookError(r.c, err)
	}
	return WriteAttachedStreamError(r.c, err)
}

// ProxyContext 将框架状态限制在接入层，同一请求只创建一次编排状态。
func ProxyContext(c *gin.Context) *proxycore.ProxyContext {
	if state := RequestState(c).Core; state != nil {
		return state
	}
	state := proxycore.NewProxyContext(c.Request, proxyResponse{c})
	state.Services = RequestState(c).Services
	RequestState(c).Core = state
	return state
}

// HTTPContext 是核心请求到 HTTP 交付层的单向视图。当前请求始终由 core 持有。
func HTTPContext(core *proxycore.ProxyContext) *gin.Context {
	output, ok := core.Writer.(proxyResponse)
	if !ok {
		panic("HTTP 交付缺少 Gin 响应适配器")
	}
	output.c.Request = core.Request
	return output.c
}

// ReplaceHTTPRequest 供 HTTP 特有生命周期显式更新核心请求，避免隐含的回调回写。
func ReplaceHTTPRequest(c *gin.Context, request *http.Request) {
	if core := RequestState(c).Core; core != nil {
		core.Request = request
	}
	c.Request = request
}

// RunProxyRequest 认证后直接执行核心协议契约。
func RunProxyRequest(c *gin.Context, env *config.EnvConfig, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler, spec proxycore.ProtocolSpec) {
	middleware.ProxyAuthMiddleware(env)(c)
	if c.IsAborted() {
		return
	}
	state := ProxyContext(c)
	proxycore.RunProxyRequest(state, env, cfg, sch, spec)
	HTTPContext(state)
}

// SafetyContext 返回当前请求的安全绑定，不以尚未同步的 c.Request 覆盖已存在的 core.Request。
func SafetyContext(c *gin.Context) *proxycore.ProxyContext {
	if core := RequestState(c).Core; core != nil {
		return core
	}
	return ProxyContext(c)
}
