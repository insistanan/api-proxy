package messages

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/proxycore"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestResponseModel_ChatUpstreamWithMetadataOnly(t *testing.T) {
	outbound := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case outbound <- gjson.GetBytes(body, "model").Str:
		default:
			http.Error(w, "unexpected retry", http.StatusBadRequest)
			return
		}
		if gjson.GetBytes(body, "stream").Bool() {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, `data: {"model":"reported-stream","choices":[{"index":0,"delta":{"role":"assistant","content":"answer"},"finish_reason":null}]}

data: {"model":"reported-stream","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}

data: [DONE]

`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":"chat-1","model":"reported-json","choices":[{"index":0,"message":{"role":"assistant","content":"answer"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
	}))
	t.Cleanup(server.Close)

	dir := t.TempDir()
	store, err := logger.Open(filepath.Join(dir, "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	logs := metrics.NewRequestLogStore(store)
	cfg, err := config.NewConfigManager(filepath.Join(dir, "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfg.Close()) })
	_, err = cfg.AddChannel("messages", config.UpstreamConfig{
		UpstreamIdentity:     config.UpstreamIdentity{Name: "chat", BaseURL: server.URL, ServiceType: "openai", APIKeys: []string{"fixture"}},
		UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: map[string][]string{"alias": {"target"}}},
	})
	require.NoError(t, err)
	sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{
		scheduler.ChannelKindMessages: metrics.NewMetricsManager(),
	}, session.NewTraceAffinityManager(), urlhealth.NewURLManager(time.Second, 3))
	t.Cleanup(sch.Stop)
	env := config.DefaultEnvConfig()
	env.ProxyAccessKey = "fixture-access"
	env.EnableRequestLogs, env.EnableResponseLogs = false, false
	env.LogCaptureMode = "metadata"
	env.RewriteResponseModel = true
	router := gin.New()
	router.Use(common.BindProxyServices(proxycore.Services{RequestLogs: logs}))
	router.POST("/v1/messages", Handler(env, cfg, sch))

	for _, stream := range []bool{false, true} {
		body := fmt.Sprintf(`{"model":"alias","stream":%t,"max_tokens":100,"messages":[{"role":"user","content":"hello"}]}`, stream)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
		req.Header.Set("X-Api-Key", env.ProxyAccessKey)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "answer")
		if stream {
			require.Contains(t, rec.Body.String(), `"model":"alias"`)
			require.NotContains(t, rec.Body.String(), "reported-stream")
		}
	}
	require.Len(t, outbound, 2)
	require.NoError(t, store.Flush())
	entries, total, err := logs.ListPage(t.Context(), logger.RequestLogPageOptions{Search: "REPORTED-"})
	require.NoError(t, err)
	require.Equal(t, int64(2), total)
	require.Len(t, entries, 2)
	for _, entry := range entries {
		require.Equal(t, "alias", entry.Model)
		require.Equal(t, "target", entry.ResolvedModel)
		require.Equal(t, "alias -> target", entry.Transform)
		require.Equal(t, "target", <-outbound)
		require.Equal(t, "target", entry.SentUpstreamModel)
		require.Equal(t, map[bool]string{false: "reported-json", true: "reported-stream"}[entry.Stream], entry.UpstreamResponseModel)
		require.False(t, entry.UpstreamResponseModelConflict)
	}
}
