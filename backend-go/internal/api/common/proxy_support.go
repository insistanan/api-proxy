package common

import (
	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/contract"
	"insistanan/api-proxy/internal/proxycore"
	"net/http"
)

func BindCompactionRequest(c *gin.Context, kind string, body []byte) (contract.CompactionRequest, error) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.BindCompactionRequest(state, kind, body)
}
func ResolveCompactionSource(c *gin.Context, cfg *config.ConfigManager, sch *scheduler.ChannelScheduler, kind scheduler.ChannelKind, body []byte, model, conversationID string) (*config.UpstreamConfig, int, error) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.ResolveCompactionSource(state, cfg, sch, kind, body, model, conversationID)
}
func ResolveConversationIdentity(c *gin.Context, bodyBytes []byte) conversation.Identity {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.ResolveConversationIdentity(state, bodyBytes)
}
func ExtractConversationID(c *gin.Context, bodyBytes []byte) string {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.ExtractConversationID(state, bodyBytes)
}
func HandleAllChannelsFailed(c *gin.Context, fuzzyMode bool, failure *proxycore.FailoverError, lastError error, apiType string) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	proxycore.HandleAllChannelsFailed(state, fuzzyMode, failure, lastError, apiType)
}
func HandleAllKeysFailed(c *gin.Context, fuzzyMode bool, failure *proxycore.FailoverError, lastError error, apiType string) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	proxycore.HandleAllKeysFailed(state, fuzzyMode, failure, lastError, apiType)
}
func RequestLogEnv(c *gin.Context, env *config.EnvConfig) *config.EnvConfig {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.RequestLogEnv(state, env)
}
func ReadRequestBody(c *gin.Context, maxBodySize int64) ([]byte, error) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.ReadRequestBody(state, maxBodySize)
}
func RestoreRequestBody(c *gin.Context, bodyBytes []byte) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	proxycore.RestoreRequestBody(state, bodyBytes)
}
func LogOriginalRequest(c *gin.Context, bodyBytes []byte, envCfg *config.EnvConfig, apiType string) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	proxycore.LogOriginalRequest(state, bodyBytes, envCfg, apiType)
}
func IsQuickTestRequest(c *gin.Context, bodyBytes []byte) bool {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.IsQuickTestRequest(state, bodyBytes)
}
func BindRequestLogID(c *gin.Context) string {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.BindRequestLogID(state)
}
func AttachRequestLogID(c *gin.Context, req *http.Request) *http.Request {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.AttachRequestLogID(state, req)
}
func RequestLogID(c *gin.Context) string {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	return proxycore.RequestLogID(state)
}
func ResetRequestLogFirstToken(c *gin.Context) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	proxycore.ResetRequestLogFirstToken(state)
}
func MarkRequestLogFirstToken(c *gin.Context) {
	state := ProxyContext(c)
	if state != nil {
		defer func() { syncProxyToHTTP(c, state) }()
	}
	proxycore.MarkRequestLogFirstToken(state)
}
