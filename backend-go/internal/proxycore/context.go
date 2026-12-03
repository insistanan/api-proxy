package proxycore

import (
	"context"
	"insistanan/api-proxy/internal/orchestration/cachekeepalive"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/safety/pipeline"
	"insistanan/api-proxy/internal/storage/logger"
	"net/http"
	"time"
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
	RequestID, ConversationID, BranchKey string
	ClaudeCodeDisguise, CodexDisguise    bool
	Compaction                           contract.CompactionRequest
	compactionSource                     *compactionSourceTarget
	lifecycle                            *logger.RequestLifecycle
	startedAt, firstTokenAt              time.Time
	availability                         *availabilityObservation
	keepalive                            *cachekeepalive.Turn
}

// ProxyContext 是已经通过入口鉴权的请求，不持有 HTTP 框架上下文。
type ProxyContext struct {
	*pipeline.RequestBinding
	Request *http.Request
	Writer  ResponsePort
	State   RequestState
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
