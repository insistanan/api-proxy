package common

import (
	"net/http"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
)

func BindResponseSession(c *Context, snapshot *types.Session) {
	RequestState(c).ResponseSession = snapshot
}
func ResponseSessionForRequest(c *Context) *types.Session {
	return RequestState(c).ResponseSession
}
func ResponseToolsForRequest(c *Context) *converters.ResponseToolContext {
	return RequestState(c).ResponseTools
}

// ConvertToProviderRequest 只在 HTTP 边界读取入站请求并消费转换结果。
// Provider 在同一轮请求中复用，保留普通响应与流式回程所需的转换状态。
func ConvertToProviderRequest(c *Context, provider providers.RequestBuilder, upstream *config.UpstreamConfig, apiKey string) (*http.Request, error) {
	state := RequestState(c)
	state.PreviousIDDropped = false
	state.HistoryBoundary = false
	state.ResponseTools = nil
	body, err := upstreamreq.ReadBufferedBody(c.Request)
	if err != nil {
		return nil, err
	}
	var responsesEnvelope *types.ResponsesRequest
	if state.ResponsesRequest != nil && SameBodySlice(state.ResponsesRequestBody, body) {
		responsesEnvelope = state.ResponsesRequest
	}
	var claudeRequest *types.ClaudeRequest
	if SameBodySlice(state.ClaudeRequestBody, body) {
		claudeRequest = state.ClaudeRequest
	}
	core := ProxyContext(c)
	outcome, err := providers.BuildUpstreamRequest(provider, providers.RequestInput{
		Ctx:               providers.WithCacheLease(c.Request.Context(), conversation.RequestLeaseFrom(c.Request.Context()).Store),
		Chains:            session.DefaultResponseChainManager(),
		GeminiShadows:     core.Services.GeminiShadows,
		ReasoningCache:    core.Services.ReasoningCache,
		Method:            c.Request.Method,
		Path:              c.Request.URL.Path,
		RawQuery:          c.Request.URL.RawQuery,
		Header:            c.Request.Header,
		Body:              body,
		Query:             c.Query,
		ConversationID:    core.State.ConversationID,
		ResponseSession:   state.ResponseSession,
		ResponsesEnvelope: responsesEnvelope,
		ClaudeRequest:     claudeRequest,
	}, upstream, apiKey)
	if outcome != nil {
		state.PreviousIDDropped = outcome.PreviousIDDropped
		state.HistoryBoundary = outcome.HistoryBoundary
		state.ResponseTools = outcome.ResponseTools
	}
	if err != nil {
		return nil, err
	}
	return outcome.Request, nil
}
