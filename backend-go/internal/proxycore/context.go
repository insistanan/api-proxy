package proxycore

import (
	"context"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/orchestration/cachekeepalive"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

// ResponsePort 由 API 层实现，编排层只报告交付结果与错误。
type ResponsePort interface {
	JSON(int, any)
	Data(int, string, []byte)
	Header(string, string)
	Status() int
	Written() bool
	SafetyError(error, bool, bool) error
}

// RequestState 显式保存同一请求及全部候选共享的状态。
type RequestState struct {
	Kind                                 scheduler.ChannelKind
	Model                                string
	Stream                               bool
	RequestID, ConversationID, BranchKey string
	Compaction                           contract.CompactionRequest
	// 仅供原生 Chat 入口、身份观测和候选构建只读共享，正文改写后不可复用。
	ParsedBodyMap           map[string]any
	ParsedBodyBytes         []byte
	compactionSource        *compactionSourceTarget
	lifecycle               *logger.RequestLifecycle
	startedAt, firstTokenAt time.Time
	availability            *availabilityObservation
	quickTest               bool
	sawRateLimit            bool
	rateLimits              *rateLimitRetries
	keepalive               *cachekeepalive.Turn
}

// Services 由装配层提供；请求编排不通过调度器定位会话、日志和保活任务。
// 生命周期由应用拥有，字段在路由注册后保持不变。
type Services struct {
	Conversations  *conversation.Registry
	RequestLogs    *metrics.RequestLogStore
	CacheKeepalive *cachekeepalive.Manager
	GeminiShadows  *providers.GeminiShadowStore
	ReasoningCache *providers.ReasoningCache
}

// ProxyContext 是已经通过入口鉴权的请求，不持有 HTTP 框架上下文。
type ProxyContext struct {
	*pipeline.RequestBinding
	Request  *http.Request
	Writer   ResponsePort
	State    RequestState
	Services Services
}

func NewProxyContext(request *http.Request, output ResponsePort) *ProxyContext {
	return &ProxyContext{Request: request, Writer: output, RequestBinding: &pipeline.RequestBinding{Ctx: request.Context()}}
}
func (c *ProxyContext) RequestContext() context.Context { return c.Request.Context() }
func (c *ProxyContext) GetHeader(key string) string     { return c.Request.Header.Get(key) }
func (c *ProxyContext) Query(key string) string         { return c.Request.URL.Query().Get(key) }
func (c *ProxyContext) Header(key, value string)        { c.Writer.Header(key, value) }
func (c *ProxyContext) JSON(status int, payload any)    { c.Writer.JSON(status, payload) }
func (c *ProxyContext) Data(status int, contentType string, body []byte) {
	c.Writer.Data(status, contentType, body)
}
