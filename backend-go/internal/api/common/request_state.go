package common

import (
	"github.com/gin-gonic/gin"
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

const requestStateKey = "api.request_state"

func RequestState(c *gin.Context) *HTTPRequestState {
	if value, exists := c.Get(requestStateKey); exists {
		return value.(*HTTPRequestState)
	}
	state := &HTTPRequestState{}
	// 状态不随标准 Context 进入后台任务，避免持有可复用的 Gin Context。
	c.Set(requestStateKey, state)
	return state
}
