package common_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"insistanan/api-proxy/internal/api/messages"
	"insistanan/api-proxy/internal/api/responses"
	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestChannelInferenceModes_QuickTest(t *testing.T) {
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cfg.Close() })
	outbound := make(chan []byte, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		select {
		case outbound <- body:
		default:
			http.Error(w, "unexpected retry", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"resp_test","object":"response","status":"completed","model":"m","output":[{"id":"msg","type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]}],"usage":{"input_tokens":12,"output_tokens":1}}`)
	}))
	t.Cleanup(server.Close)
	up := config.UpstreamConfig{
		UpstreamIdentity:  config.UpstreamIdentity{Name: "quick", BaseURL: server.URL, ServiceType: "responses", APIKeys: []string{"fixture"}},
		UpstreamReasoning: config.UpstreamReasoning{PersistentMode: "on", ReasoningEffort: "high"},
	}
	up.ExtraParams = map[string]string{"reasoning.experimental.persistent.deadline": "24h"}
	added, err := cfg.AddChannel("messages", up)
	require.NoError(t, err)
	sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{"messages": metrics.NewMetricsManager()}, session.NewTraceAffinityManager(), urlhealth.NewURLManager(time.Second, 3))
	t.Cleanup(sch.Stop)
	env := config.DefaultEnvConfig()
	env.ProxyAccessKey = "fixture-access"
	router := gin.New()
	router.POST("/v1/messages", messages.Handler(env, cfg, sch))
	body := fmt.Sprintf(`{"model":"m","max_tokens":100,"messages":[{"role":"user","content":"hello"}],"metadata":{"channel_index":%d}}`, added.Index)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Api-Key", env.ProxyAccessKey)
	req.Header.Set("X-Proxy-Purpose", "quick_test")
	req.Header.Set("X-Channel-ID", added.ID)
	req.Header.Set("X-Proxy-Test-Effort", "low")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Len(t, outbound, 1)
	got := gjson.ParseBytes(<-outbound)
	require.Equal(t, "low", got.Get("reasoning.effort").Str)
	require.False(t, got.Get("reasoning.experimental.persistent").Exists())
	require.Empty(t, got.Get("tools").Array())
	saved, err := cfg.GetChannelAtIndex("messages", added.Index)
	require.NoError(t, err)
	require.Equal(t, "on", saved.PersistentMode)
	require.Equal(t, "high", saved.ReasoningEffort)
}

func TestChannelInferenceModes_ChangeDuringRequest(t *testing.T) {
	for _, entry := range []string{"messages", "responses"} {
		for _, service := range []string{"responses", "claude"} {
			t.Run(entry+"/"+service, func(t *testing.T) {
				testInferenceModeChange(t, entry, service, config.ClientIdentityOpenCode)
			})
		}
	}
	t.Run("messages/responses/claude-code", func(t *testing.T) {
		testInferenceModeChange(t, "messages", "responses", config.ClientIdentityClaudeCode)
	})
}

func testInferenceModeChange(t *testing.T, entry, service, identity string) {
	const beta = "fast-mode-2026-02-01"
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = cfg.Close() })
	up := config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
		Name: "modes", ServiceType: service, APIKeys: []string{"fixture"}, ClientIdentityMode: identity,
	}}
	off := "off"
	var update config.UpstreamUpdate
	if service == "responses" {
		up.GPTFastMode, up.PersistentMode, up.ReasoningEffort = "on", "on", "high"
		up.ExtraParams = map[string]string{"service_tier": "priority", "reasoning.effort": "low"}
		update.GPTFastMode, update.PersistentMode = &off, &off
	} else {
		up.ClaudeFastMode = "on"
		up.ExtraParams = map[string]string{"speed": "standard"}
		update.ClaudeFastMode = &off
	}
	type sent struct {
		body, beta string
	}
	outbound := make(chan sent, 2)
	var calls atomic.Int32
	var index atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		id := calls.Add(1)
		if id > 2 {
			http.Error(w, "unexpected retry", 400)
			return
		}
		outbound <- sent{string(body), strings.Join(r.Header.Values("Anthropic-Beta"), ",")}
		// 在第一轮尚未交付时切换渠道，验证它能正常完成且下一轮立即用新值。
		if id == 1 {
			if _, err := cfg.UpdateChannel(entry, int(index.Load()), update); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if service == "responses" {
			fmt.Fprintf(w, `{"id":"resp_%d","object":"response","status":"completed","model":"m","output":[{"id":"msg","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"answer","annotations":[]}]}],"usage":{"input_tokens":12,"output_tokens":1}}`, id)
		} else {
			fmt.Fprintf(w, `{"id":"msg_%d","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"answer"}],"stop_reason":"end_turn","usage":{"input_tokens":12,"output_tokens":1}}`, id)
		}
	}))
	t.Cleanup(server.Close)
	up.BaseURL = server.URL
	added, err := cfg.AddChannel(entry, up)
	require.NoError(t, err)
	index.Store(int64(added.Index))
	kind := scheduler.ChannelKind(entry)
	sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{kind: metrics.NewMetricsManager()}, session.NewTraceAffinityManager(), urlhealth.NewURLManager(time.Second, 3))
	t.Cleanup(sch.Stop)
	env := config.DefaultEnvConfig()
	env.ProxyAccessKey = "fixture-access"
	path := "/v1/" + entry
	router := gin.New()
	body := `{"model":"m","max_tokens":100,"speed":"fast","messages":[{"role":"user","content":"hello"}]}`
	if entry == "messages" {
		router.POST(path, messages.Handler(env, cfg, sch))
	} else {
		manager, err := session.NewPersistentSessionManager(filepath.Join(t.TempDir(), "sessions.db"), time.Hour, 0, 0)
		require.NoError(t, err)
		t.Cleanup(manager.Stop)
		router.POST(path, responses.Handler(env, cfg, manager, sch))
		body = `{"model":"m","input":"hello"}`
		if service == "responses" {
			body = `{"model":"m","input":"hello","service_tier":"fast","reasoning":{"experimental":{"persistent":{"deadline":"24h"}}},"tools":[{"type":"clock"}]}`
		}
	}
	for _, enabled := range []bool{true, false} {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer fixture-access")
		req.Header.Set("Content-Type", "application/json")
		if entry == "messages" {
			req.Header.Set("Anthropic-Beta", "other,"+beta)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "answer")
		require.Len(t, outbound, 1)
		got := <-outbound
		root := gjson.Parse(got.body)
		if service == "responses" {
			require.NotContains(t, got.beta, beta)
			if identity == config.ClientIdentityClaudeCode {
				require.Contains(t, got.beta, "other")
			}
			require.False(t, root.Get("speed").Exists())
			require.Equal(t, 1, strings.Count(got.body, `"service_tier"`))
			if enabled {
				require.Equal(t, "fast", root.Get("service_tier").Str)
				require.Equal(t, "24h", root.Get("reasoning.experimental.persistent.deadline").Str)
				require.False(t, root.Get("reasoning.effort").Exists())
				require.JSONEq(t, `[{"type":"clock"}]`, root.Get("tools").Raw)
			} else {
				require.Equal(t, "default", root.Get("service_tier").Str)
				require.Equal(t, "low", root.Get("reasoning.effort").Str)
				require.False(t, root.Get("reasoning.experimental.persistent").Exists())
				require.Empty(t, root.Get("tools").Array())
			}
		} else {
			require.False(t, root.Get("service_tier").Exists())
			if entry == "messages" {
				require.Contains(t, got.beta, "other")
			}
			if enabled {
				require.Equal(t, 1, strings.Count(got.beta, beta))
				require.Equal(t, 1, strings.Count(got.body, `"speed"`))
				require.Equal(t, "fast", root.Get("speed").Str)
			} else {
				require.NotContains(t, got.beta, beta)
				require.False(t, root.Get("speed").Exists())
			}
		}
	}
}
