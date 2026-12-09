package common

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/proxycore"
)

func TestRunProxyRequest_AuthenticatesBeforeParsing(t *testing.T) {
	for _, key := range []string{"", "wrong", "expected"} {
		t.Run("key="+key, func(t *testing.T) {
			parsed := false
			router := gin.New()
			router.POST("/v1/messages", func(c *gin.Context) {
				RunProxyRequest(c, &config.EnvConfig{ProxyAccessKey: "expected", MaxRequestBodySize: 1024}, nil, nil, proxycore.ProtocolSpec{
					Kind: scheduler.ChannelKindMessages,
					ParseRequest: func(c *proxycore.ProxyContext, body []byte) (string, bool, []string, bool) {
						parsed = true
						require.JSONEq(t, `{"model":"test"}`, string(body))
						c.JSON(http.StatusBadRequest, gin.H{"error": "stop after parsing"})
						return "", false, nil, false
					},
				})
				if key != "expected" {
					_, exists := c.Get(requestStateKey)
					require.False(t, exists, "鉴权失败不应创建编排状态")
				}
			})
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"test"}`))
			req.Header.Set("x-api-key", key)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			if key == "expected" {
				require.True(t, parsed)
				require.Equal(t, http.StatusBadRequest, response.Code)
			} else {
				require.False(t, parsed)
				require.Equal(t, http.StatusUnauthorized, response.Code)
			}
		})
	}
}

func TestSafetyContext_UsesCurrentCoreRequest(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	core := ProxyContext(c)
	ctx, cancel := context.WithCancel(core.Request.Context())
	defer cancel()
	core.Request = core.Request.WithContext(ctx)
	// 核心已替换请求但尚未进入 HTTP 回调；读取安全上下文不能用旧请求覆盖它。
	binding := SafetyContext(c)
	cancel()
	require.ErrorIs(t, binding.RequestContext().Err(), context.Canceled)
	require.Same(t, core, binding)
}

func TestProxyContext_PreservesCoreRequestUntilHTTPDelivery(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	original := c.Request
	core := ProxyContext(c)
	ctx, cancel := context.WithCancel(core.Request.Context())
	defer cancel()
	updated := core.Request.WithContext(ctx)
	core.Request = updated
	require.Same(t, core, ProxyContext(c))
	require.Same(t, updated, core.Request)
	require.Same(t, original, c.Request)
	require.Same(t, c, HTTPContext(core))
	require.Same(t, updated, c.Request)
	cancel()
	require.ErrorIs(t, c.Request.Context().Err(), context.Canceled)
}

func TestReplaceHTTPRequest_PreservesHTTPLifecycle(t *testing.T) {
	for _, initialized := range []bool{false, true} {
		t.Run(map[bool]string{false: "before_core", true: "after_core"}[initialized], func(t *testing.T) {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			if initialized {
				ProxyContext(c)
			}
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			updated := c.Request.WithContext(ctx)
			ReplaceHTTPRequest(c, updated)
			core := ProxyContext(c)
			require.Same(t, updated, core.Request)
			HTTPContext(core)
			require.Same(t, updated, c.Request)
			cancel()
			require.ErrorIs(t, core.RequestContext().Err(), context.Canceled)
		})
	}
}
