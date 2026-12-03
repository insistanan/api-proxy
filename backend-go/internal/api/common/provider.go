package common

import (
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"net/http"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
)

func BindResponseSession(c *gin.Context, snapshot *types.Session) {
	RequestState(c).ResponseSession = snapshot
}
func ResponseSessionForRequest(c *gin.Context) *types.Session {
	return RequestState(c).ResponseSession
}
func ResponseToolsForRequest(c *gin.Context) *converters.ResponseToolContext {
	return RequestState(c).ResponseTools
}

// ConvertToProviderRequest 只在 HTTP 边界读取入站请求并消费转换结果。
// Provider 在同一轮请求中复用，保留普通响应与流式回程所需的转换状态。
func ConvertToProviderRequest(c *gin.Context, provider providers.Provider, upstream *config.UpstreamConfig, apiKey string) (*http.Request, []byte, error) {
	state := RequestState(c)
	state.PreviousIDDropped = false
	state.HistoryBoundary = false
	state.ResponseTools = nil
	body, err := upstreamreq.ReadBufferedBody(c.Request)
	if err != nil {
		return nil, nil, err
	}
	core := ProxyContext(c)
	outcome, err := providers.BuildUpstreamRequest(provider, providers.RequestInput{
		Ctx:                providers.WithCacheLease(c.Request.Context(), conversation.RequestLeaseFrom(c.Request.Context()).Store),
		Chains:             session.DefaultResponseChainManager(),
		Method:             c.Request.Method,
		Path:               c.Request.URL.Path,
		RawQuery:           c.Request.URL.RawQuery,
		Header:             c.Request.Header,
		Body:               body,
		Query:              c.Query,
		ConversationID:     core.State.ConversationID,
		ResponseSession:    state.ResponseSession,
		ClaudeCodeDisguise: core.State.ClaudeCodeDisguise,
		CodexDisguise:      core.State.CodexDisguise,
	}, upstream, apiKey)
	if outcome != nil {
		state.PreviousIDDropped = outcome.PreviousIDDropped
		state.HistoryBoundary = outcome.HistoryBoundary
		state.ResponseTools = outcome.ResponseTools
	}
	if err != nil {
		return nil, body, err
	}
	return outcome.Request, outcome.OriginalBody, nil
}
