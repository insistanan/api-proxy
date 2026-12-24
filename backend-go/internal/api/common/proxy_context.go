package common

import (
	"context"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/proxycore"
)

type proxyResponse struct{ c *Context }

// BindProxyServices 将应用拥有的依赖直接绑定到请求编排，覆盖普通与 compact 入口。
func BindProxyServices(services proxycore.Services) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			state := &HTTPRequestState{Services: services}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestStateKey{}, state)))
		})
	}
}

func (r proxyResponse) JSON(status int, body any) { r.c.JSON(status, body) }
func (r proxyResponse) Data(status int, contentType string, body []byte) {
	r.c.Data(status, contentType, body)
}
func (r proxyResponse) SetReadDeadline(deadline time.Time) error {
	return http.NewResponseController(r.c.Writer).SetReadDeadline(deadline)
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
func ProxyContext(c *Context) *proxycore.ProxyContext {
	state := RequestState(c)
	if state.Core == nil {
		state.Core = proxycore.NewProxyContext(c.Request, proxyResponse{c})
		state.Core.Services = state.Services
	}
	return state.Core
}

// HTTPContext 是核心请求到 HTTP 交付层的单向视图。当前请求始终由 core 持有。
func HTTPContext(core *proxycore.ProxyContext) *Context {
	output, ok := core.Writer.(proxyResponse)
	if !ok {
		panic("HTTP 交付缺少响应适配器")
	}
	output.c.Request = core.Request
	return output.c
}

// ReplaceHTTPRequest 供 HTTP 特有生命周期显式更新核心请求，避免隐含的回调回写。
func ReplaceHTTPRequest(c *Context, request *http.Request) {
	state := RequestState(c)
	if request.Context().Value(requestStateKey{}) != state {
		request = request.WithContext(context.WithValue(request.Context(), requestStateKey{}, state))
	}
	if core := state.Core; core != nil {
		core.Request = request
		core.Ctx = request.Context()
	}
	c.Request = request
}

// RunProxyRequest 认证后直接执行核心协议契约。
func RunProxyRequest(c *Context, env *config.EnvConfig, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler, spec proxycore.ProtocolSpec) {
	if !middleware.AuthorizeProxy(c.Writer, c.Request, env) {
		return
	}
	// 入口捕获一次不可变伪装快照并绑定到请求上下文，避免同一次请求及重试期间读到分裂版本。
	ReplaceHTTPRequest(c, c.Request.WithContext(
		upstreamreq.WithDisguiseSnapshot(c.Request.Context(), upstreamreq.CurrentDisguiseSnapshot()),
	))
	state := ProxyContext(c)
	proxycore.RunProxyRequest(state, env, cfg, sch, spec)
	HTTPContext(state)
}
