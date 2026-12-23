package common

import (
	"context"

	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/protocol/converters"
	"insistanan/api-proxy/internal/protocol/providers"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/proxycore"
)

// HTTPRequestState 保存只由协议入口与交付阶段使用的类型化状态。
type HTTPRequestState struct {
	Services                             proxycore.Services
	Core                                 *proxycore.ProxyContext
	Provider                             providers.Provider
	ResponseSession                      *types.Session
	ResponseTools                        *converters.ResponseToolContext
	ResponsesTurn                        *session.Turn
	PreviousIDDropped, HistoryBoundary   bool
	GeminiRequest                        *types.GeminiRequest
	GeminiToolSequence, NativeImageCount int
}

type requestStateKey struct{}

func RequestState(c *Context) *HTTPRequestState {
	if state, _ := c.Request.Context().Value(requestStateKey{}).(*HTTPRequestState); state != nil {
		return state
	}
	state := &HTTPRequestState{}
	c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), requestStateKey{}, state))
	return state
}
