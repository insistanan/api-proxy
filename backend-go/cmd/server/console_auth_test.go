package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/pipeline"
)

func TestConsoleProxy_SeparatesCredentialsAndPreservesUpstreamPath(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/messages", r.URL.Path)
		assert.Equal(t, "Bearer upstream-key", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(`{"id":"message","type":"message","role":"assistant","model":"model","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`))
		assert.NoError(t, err)
	}))
	defer upstream.Close()
	r, a := newChannelAdminTestRouter(t)
	a.envCfg = config.DefaultEnvConfig()
	a.envCfg.ProxyAccessKey = "proxy-secret"
	a.envCfg.ProxyLoginKey = "console-secret"
	a.contentSafetyPipeline = pipeline.NewContentSafetyPipeline(a.cfgManager)
	_, err := a.cfgManager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
		Name: "console test", ServiceType: "claude", BaseURL: upstream.URL, APIKeys: []string{"upstream-key"},
	}})
	require.NoError(t, err)
	a.setupProxyEndpoints(r)
	for _, test := range []struct {
		path, key string
		status    int
	}{
		{"/v1/messages", "console-secret", 401},
		{"/api/console/v1/messages", "proxy-secret", 401},
		{"/api/console/v1/messages", "", 401},
		{"/api/console/v1/messages", "console-secret", 200},
		{"/v1/messages", "proxy-secret", 200},
	} {
		req := httptest.NewRequest(http.MethodPost, test.path, strings.NewReader(`{"model":"model","max_tokens":32,"messages":[{"role":"user","content":"hello"}]}`))
		req.Header.Set("x-api-key", test.key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, test.status, w.Code, "%s: %s", test.path, w.Body.String())
	}
}
