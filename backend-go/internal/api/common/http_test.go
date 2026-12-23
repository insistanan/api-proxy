package common

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestHTTPContext_RequestReplacementAndStatus(t *testing.T) {
	router := NewRouter()
	router.Get("/files/{id}", Handle(func(c *Context) {
		require.Equal(t, "测试", c.Param("id"))
		RequestState(c).GeminiToolSequence = 7
		core := ProxyContext(c)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ReplaceHTTPRequest(c, c.Request.WithContext(ctx))
		require.Equal(t, 7, RequestState(c).GeminiToolSequence)
		require.Same(t, core, ProxyContext(c))
		require.Same(t, c.Request, core.Request)
		cancel()
		require.ErrorIs(t, HTTPContext(core).Request.Context().Err(), context.Canceled)
		require.ErrorIs(t, core.Ctx.Err(), context.Canceled)
		c.Status(http.StatusNoContent)
		require.False(t, c.Writer.Written())
	}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/files/%E6%B5%8B%E8%AF%95", nil))
	require.Equal(t, http.StatusNoContent, rec.Code)
	require.Empty(t, rec.Body.String())
}

type failingFlushRecorder struct {
	*httptest.ResponseRecorder
	err error
}

func (w failingFlushRecorder) FlushError() error { return w.err }

func TestWriteStream_FlushFailureAfterDelivery(t *testing.T) {
	failure := errors.New("flush failed")
	rec := httptest.NewRecorder()
	Handle(func(c *Context) {
		SetSSEHeaders(c)
		c.Status(http.StatusAccepted)
		require.False(t, c.Writer.Written())
		err := WriteStreamString(c.Writer, c.Writer, "data: ok\n\n")
		var downstream *types.DownstreamWriteError
		require.ErrorAs(t, err, &downstream)
		require.ErrorIs(t, downstream.Err, failure)
		require.True(t, c.Writer.Written())
		c.Status(500)
	})(failingFlushRecorder{rec, failure}, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, http.StatusAccepted, rec.Code)
	require.Equal(t, "data: ok\n\n", rec.Body.String())
}

func TestRouter_NoImplicitRedirect(t *testing.T) {
	router := NewRouter()
	router.Route("/api", func(api Router) {
		api.Get("/list", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) })
		api.Post("/models/*", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	})
	for _, tc := range []struct {
		method, path string
		status       int
	}{
		{"GET", "/api/list/?page=2", 404},
		{"POST", "/api/models?type=test", 404},
		{"POST", "/api/models/name/", 204},
		{"POST", "/api/list", 405},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		require.Equal(t, tc.status, rec.Code, tc.path)
		require.Empty(t, rec.Header().Get("Location"), tc.path)
	}
}

func TestRequireService_AuthBeforeUnavailable(t *testing.T) {
	router := NewRouter()
	auth := middleware.AdminAuthMiddleware(&config.EnvConfig{ProxyLoginKey: "test"})
	router.With(auth, RequireService(false, "服务不可用")).Get("/service", func(http.ResponseWriter, *http.Request) {
		t.Fatal("不可用的服务不应被调用")
	})
	req := httptest.NewRequest(http.MethodGet, "/service", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusUnauthorized, response.Code)
	req.Header.Set("Authorization", "Bearer test")
	response = httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	require.JSONEq(t, `{"error":"服务不可用"}`, response.Body.String())
}

func BenchmarkHTTPDelivery(b *testing.B) {
	router := NewRouter()
	router.Get("/items/{id}", Handle(func(c *Context) { RequestState(c); c.Status(http.StatusNoContent) }))
	request := httptest.NewRequest("GET", "/items/sample", nil)
	b.ReportAllocs()
	for b.Loop() {
		router.ServeHTTP(httptest.NewRecorder(), request)
	}
}

func TestServeInternal_IsolatesNestedRequest(t *testing.T) {
	router := NewRouter()
	router.Post("/v1beta/models/*", Handle(func(c *Context) {
		require.Equal(t, "vendor/model:countTokens", c.Param("*"))
		require.Zero(t, RequestState(c).GeminiToolSequence)
		require.ErrorIs(t, c.Request.Context().Err(), context.Canceled)
		c.Status(204)
	}))
	router.Get("/api/members/{id}", Handle(func(c *Context) {
		RequestState(c).GeminiToolSequence = 9
		ctx, cancel := context.WithCancel(c.Request.Context())
		cancel()
		req := httptest.NewRequestWithContext(ctx, "POST", "/v1beta/models/vendor%2Fmodel:countTokens", nil)
		rec := httptest.NewRecorder()
		ServeInternal(router, rec, req)
		require.Equal(t, 204, rec.Code)
		require.Equal(t, "sample", c.Param("id"))
		require.Equal(t, 9, RequestState(c).GeminiToolSequence)
		c.Status(202)
	}))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/members/sample", nil))
	require.Equal(t, 202, rec.Code)
}
