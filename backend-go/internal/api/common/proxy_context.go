package common

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
	"net/http"
	"time"
)

type proxyResponse struct{ c *gin.Context }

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
		state.Request = c.Request
		return state
	}
	state := proxycore.NewProxyContext(c.Request, proxyResponse{c})
	RequestState(c).Core = state
	return state
}

func syncProxyToHTTP(c *gin.Context, state *proxycore.ProxyContext) {
	c.Request = state.Request
}

// RunProxyRequest 在交给编排层之前认证，并适配协议回调中的 HTTP 读写。
func RunProxyRequest(c *gin.Context, env *config.EnvConfig, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler, spec ProtocolSpec) {
	middleware.ProxyAuthMiddleware(env)(c)
	if c.IsAborted() {
		return
	}
	state := ProxyContext(c)
	enter := func(core *proxycore.ProxyContext) func() {
		syncProxyToHTTP(c, core)
		return func() { core.Request = c.Request }
	}
	coreSpec := proxycore.ProtocolSpec{
		Kind: spec.Kind, LogName: spec.LogName, HookPipeline: spec.HookPipeline,
		AllowContentPolicyChannelFailover: spec.AllowContentPolicyChannelFailover,
		RequestTimeoutOverride:            spec.RequestTimeoutOverride,
		ParseRequest: func(core *proxycore.ProxyContext, body []byte) (string, bool, []string, bool) {
			defer enter(core)()
			return spec.ParseRequest(c, body)
		},
		BuildUpstreamRequest: func(core *proxycore.ProxyContext, up *config.UpstreamConfig, key string, body []byte) (*http.Request, error) {
			defer enter(core)()
			return spec.BuildUpstreamRequest(c, up, key, body)
		},
		HandleSuccess: func(core *proxycore.ProxyContext, resp *http.Response, up *config.UpstreamConfig, key string, body []byte, start time.Time) (*types.Usage, error) {
			defer enter(core)()
			return spec.HandleSuccess(c, resp, up, key, body, start)
		},
	}
	if spec.PreRoute != nil {
		coreSpec.PreRoute = func(core *proxycore.ProxyContext, body []byte, model, id string, start time.Time) bool {
			defer enter(core)()
			return spec.PreRoute(c, body, model, id, start)
		}
	}
	if spec.HandleAllFailed != nil {
		coreSpec.HandleAllFailed = func(core *proxycore.ProxyContext, failure *proxycore.FailoverError, err error) {
			defer enter(core)()
			spec.HandleAllFailed(c, failure, err)
		}
	}
	if spec.HandleAllKeysFailed != nil {
		coreSpec.HandleAllKeysFailed = func(core *proxycore.ProxyContext, fuzzy bool, failure *proxycore.FailoverError, err error) {
			defer enter(core)()
			spec.HandleAllKeysFailed(c, fuzzy, failure, err)
		}
	}
	proxycore.RunProxyRequest(state, env, cfg, sch, coreSpec)
	syncProxyToHTTP(c, state)
}

// SafetyContext 返回当前请求的安全绑定，不以尚未同步的 c.Request 覆盖已存在的 core.Request。
func SafetyContext(c *gin.Context) *proxycore.ProxyContext {
	if core := RequestState(c).Core; core != nil {
		return core
	}
	return ProxyContext(c)
}
