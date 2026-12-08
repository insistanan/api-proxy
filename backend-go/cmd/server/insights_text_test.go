package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/storage/metrics"
)

func insightsTextTestEnv(t *testing.T) (*insights.Store, *config.ConfigManager, insights.TextCaller) {
	t.Helper()
	store, err := insights.Open(context.Background(), filepath.Join(t.TempDir(), "insights.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	managers := map[scheduler.ChannelKind]*metrics.MetricsManager{}
	for _, kind := range []scheduler.ChannelKind{scheduler.ChannelKindMessages, scheduler.ChannelKindResponses, scheduler.ChannelKindChat, scheduler.ChannelKindGemini} {
		m := metrics.NewMetricsManager()
		managers[kind] = m
		t.Cleanup(m.Stop)
	}
	sch := scheduler.NewChannelScheduler(manager, managers, nil, nil)
	return store, manager, newInsightsTextCaller(store, &llmgate.Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: manager, ChannelScheduler: sch})
}

func TestInsightsText_SourcePoolUsesModelGroupsAndFallback(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		group bool
	}{
		{"messages", true}, {"responses", true}, {"chat", true}, {"gemini", true},
		{"messages", false}, {"responses", false},
	} {
		t.Run(tc.kind+map[bool]string{true: "-group", false: "-fallback"}[tc.group], func(t *testing.T) {
			store, manager, call := insightsTextTestEnv(t)
			var mu sync.Mutex
			var sent []string
			for _, kind := range []string{"messages", "responses", "chat", "gemini"} {
				poolID := config.DefaultChannelPoolID
				if tc.group {
					pool, err := manager.CreateChannelPool(kind, config.ChannelPool{Name: "Grok", ModelMatcher: "grok"})
					require.NoError(t, err)
					poolID = pool.ID
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var input struct {
						Model  string `json:"model"`
						Effort string `json:"reasoning_effort"`
					}
					require.NoError(t, json.NewDecoder(r.Body).Decode(&input))
					require.Equal(t, "grok-4.7", input.Model, "实际模型不得再次映射")
					require.Equal(t, "high", input.Effort)
					require.Equal(t, "/v1/chat/completions", r.URL.Path, "入口池与上游协议独立")
					mu.Lock()
					sent = append(sent, kind)
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					_, err := w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
					require.NoError(t, err)
				}))
				t.Cleanup(server.Close)
				_, err := manager.AddChannel(kind, config.UpstreamConfig{
					UpstreamIdentity:     config.UpstreamIdentity{ID: kind, Name: kind, PoolID: poolID, BaseURL: server.URL, ServiceType: "openai", APIKeys: []string{"test"}},
					UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "other-model", ModelMapping: map[string][]string{"grok-4.7": {"wrong-double-map"}}},
					UpstreamReasoning:    config.UpstreamReasoning{ReasoningEffort: "low"},
				})
				require.NoError(t, err)
				distractorPool := config.DefaultChannelPoolID
				if !tc.group {
					pool, err := manager.CreateChannelPool(kind, config.ChannelPool{Name: "Claude", ModelMatcher: "claude"})
					require.NoError(t, err)
					distractorPool = pool.ID
				}
				_, err = manager.AddChannel(kind, config.UpstreamConfig{
					UpstreamIdentity:     config.UpstreamIdentity{ID: kind + "-wrong-group", Name: "wrong-group", PoolID: distractorPool, BaseURL: server.URL + "/wrong-group", ServiceType: "openai", APIKeys: []string{"test"}},
					UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "grok-4.7"},
				})
				require.NoError(t, err)
			}
			// 历史指向已删除渠道，只取会话入口，不再绑定历史渠道。
			now := time.Now().UnixMilli()
			require.NoError(t, store.ApplyExtractBatch(context.Background(), []insights.ExtractedRequest{{SessionKey: "source", RequestID: "r", APIType: tc.kind, StartedAt: now,
				Models: []insights.ModelObservation{{Kind: tc.kind, ChannelID: "removed-history", ResolvedModel: "grok-4.7", Success: true}},
			}}, insights.ExtractCursor{StartedAt: now, RequestID: "r"}))
			result, err := call(context.Background(), insights.TextRequest{Model: "grok-4.7", SessionKey: "source", APIType: "insights_review", Input: "ping", TimeoutSecs: 5})
			require.NoError(t, err)
			require.Equal(t, "ok", result.Text)
			mu.Lock()
			defer mu.Unlock()
			require.Equal(t, []string{tc.kind}, sent)
		})
	}
}

func TestInsightsText_FailureAndOutputBoundariesStayInSourcePool(t *testing.T) {
	for _, tc := range []struct {
		name, finish, content, wantError string
		firstFails, secondFails          bool
		firstBusy, secondBusy            bool
		wantCalls                        int
	}{
		{name: "retry-in-source-pool", firstFails: true, finish: "stop", content: "ok", wantCalls: 2},
		{name: "all-fail-never-cross-pool", firstFails: true, secondFails: true, wantError: "返回 HTTP 400", wantCalls: 2},
		{name: "sent-failure-then-busy-still-counted", firstFails: true, secondBusy: true, wantError: "返回 HTTP 400", wantCalls: 1},
		{name: "all-busy-remains-deferred", firstBusy: true, secondBusy: true, wantError: "后台任务不进入等待队列", wantCalls: 0},
		{name: "truncated", finish: "length", content: "partial", wantError: "输出上限", wantCalls: 1},
		{name: "empty", finish: "stop", wantError: "未返回文字结果", wantCalls: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, manager, call := insightsTextTestEnv(t)
			var mu sync.Mutex
			var sent []string
			for _, id := range []string{"first", "second", "other-pool"} {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					mu.Lock()
					sent = append(sent, id)
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					if (id == "first" && tc.firstFails) || (id == "second" && tc.secondFails) {
						w.WriteHeader(http.StatusBadRequest)
						_, err := w.Write([]byte(`{"error":{"message":"rejected","type":"invalid_request_error"}}`))
						require.NoError(t, err)
						return
					}
					err := json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": tc.content}, "finish_reason": tc.finish}}})
					require.NoError(t, err)
				}))
				t.Cleanup(server.Close)
				kind := "responses"
				if id == "other-pool" {
					kind = "messages"
				}
				_, err := manager.AddChannel(kind, config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: id, Name: id, BaseURL: server.URL, ServiceType: "openai", APIKeys: []string{"test"}}})
				require.NoError(t, err)
				if (id == "first" && tc.firstBusy) || (id == "second" && tc.secondBusy) {
					upstreams, _, err := manager.GetChannelConfig(kind)
					require.NoError(t, err)
					for _, upstream := range upstreams {
						if upstream.ID != id {
							continue
						}
						ctx := manager.UpstreamRequestContext(upstreamcontrol.WithScope(context.Background()), &upstream, "test")
						lease, _, _, err := upstreamcontrol.AcquireRequest(ctx)
						require.NoError(t, err)
						t.Cleanup(lease.Release)
					}
				}
			}
			require.NoError(t, manager.SaveChannelPoolLayout("responses", []config.ChannelPoolLayout{{PoolID: config.DefaultChannelPoolID, ChannelIDs: []string{"first", "second"}}}))
			_, err := call(context.Background(), insights.TextRequest{Model: "grok-4.7", Kind: "responses", Input: "ping", TimeoutSecs: 5})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
			} else {
				require.NoError(t, err)
			}
			if tc.firstBusy {
				require.ErrorIs(t, err, upstreamcontrol.ErrBackgroundBusy)
			} else {
				require.NotErrorIs(t, err, upstreamcontrol.ErrBackgroundBusy)
			}
			mu.Lock()
			defer mu.Unlock()
			require.Len(t, sent, tc.wantCalls)
			require.NotContains(t, sent, "other-pool")
		})
	}
}

func TestInsightsText_UnknownSourceRequiresExplicitProtocol(t *testing.T) {
	_, manager, call := insightsTextTestEnv(t)
	_, err := call(context.Background(), insights.TextRequest{Model: "grok-4.7"})
	require.ErrorContains(t, err, "没有唯一的来源入口协议")
	settings := manager.GetInsightsSettings()
	settings.FallbackProtocol = "responses"
	require.NoError(t, manager.UpdateInsightsSettings(settings))
	_, err = call(context.Background(), insights.TextRequest{Model: "grok-4.7"})
	require.ErrorContains(t, err, "选渠")
	require.NotContains(t, err.Error(), "来源入口协议")
}
