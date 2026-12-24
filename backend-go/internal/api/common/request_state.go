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
	ResponsesRequest                     *types.ResponsesRequest
	ResponsesRequestBody                 []byte
	PreviousIDDropped, HistoryBoundary   bool
	ClaudeRequest                        *types.ClaudeRequest
	ClaudeRequestBody                    []byte
	GeminiRequest                        *types.GeminiRequest
	GeminiRequestBody                    []byte
	GeminiToolSequence, NativeImageCount int
}

// SameBodySlice 判断两次看到的只读请求体是否指向同一份未改写切片。
// PreRequestHooks 改写正文后会分配新切片，指针或长度必然变化，从而自动失效缓存。
func SameBodySlice(a, b []byte) bool {
	return proxycore.SameBodySlice(a, b)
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
