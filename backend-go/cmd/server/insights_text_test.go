package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/safety/llmgate"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestInsightsText_HistoricalRoutingAndFailureBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name                                      string
		history, firstFails, secondFails          bool
		historyModelRemoved, fallbackModelRemoved bool
		finish, content                           string
		wantFirst, wantSecond                     int32
		wantError                                 string
	}{
		{name: "history-success", history: true, finish: "stop", content: "ok", wantFirst: 1},
		{name: "fallback-excludes-history", history: true, firstFails: true, finish: "stop", content: "ok", wantFirst: 1, wantSecond: 1},
		{name: "both-fail", history: true, firstFails: true, secondFails: true, finish: "stop", content: "ok", wantFirst: 1, wantSecond: 1, wantError: "历史渠道和重新编排均失败"},
		{name: "no-history", finish: "stop", content: "ok", wantSecond: 1},
		{name: "history-model-removed", history: true, historyModelRemoved: true, finish: "stop", content: "ok", wantSecond: 1},
		{name: "no-configured-model", fallbackModelRemoved: true, wantError: "没有配置实际模型"},
		{name: "failed-history-no-compatible-fallback", history: true, firstFails: true, fallbackModelRemoved: true, wantFirst: 1, wantError: "历史渠道和重新编排均失败"},
		{name: "truncated", history: true, finish: "length", content: "partial", wantFirst: 1, wantError: "输出上限"},
		{name: "empty", history: true, finish: "stop", wantFirst: 1, wantSecond: 1, wantError: "未返回文字结果"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store, err := insights.Open(ctx, filepath.Join(t.TempDir(), "insights.db"))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, store.Close()) })
			manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, manager.Close()) })
			managers := map[scheduler.ChannelKind]*metrics.MetricsManager{}
			for _, kind := range []scheduler.ChannelKind{scheduler.ChannelKindMessages, scheduler.ChannelKindResponses, scheduler.ChannelKindGemini, scheduler.ChannelKindChat} {
				m := metrics.NewMetricsManager()
				managers[kind] = m
				t.Cleanup(m.Stop)
			}
			sch := scheduler.NewChannelScheduler(manager, managers, nil, nil)
			var first, second, unrelated atomic.Int32
			unrelatedServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				unrelated.Add(1)
				w.WriteHeader(http.StatusBadRequest)
			}))
			t.Cleanup(unrelatedServer.Close)
			_, err = manager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "unrelated", Name: "claude-only", BaseURL: unrelatedServer.URL, ServiceType: "claude", APIKeys: []string{"test"}}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "claude-sonnet"}})
			require.NoError(t, err)
			upstream := func(count *atomic.Int32, fail bool, model string) *httptest.Server {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					count.Add(1)
					var input struct {
						Model  string `json:"model"`
						Effort string `json:"reasoning_effort"`
						Stream bool   `json:"stream"`
					}
					require.NoError(t, json.NewDecoder(r.Body).Decode(&input))
					require.Equal(t, model, input.Model)
					require.Equal(t, "high", input.Effort)
					require.True(t, input.Stream)
					w.Header().Set("Content-Type", "application/json")
					if fail {
						w.WriteHeader(http.StatusBadRequest)
						_, err := w.Write([]byte(`{"error":{"message":"test rejected","type":"invalid_request_error"}}`))
						require.NoError(t, err)
						return
					}
					err := json.NewEncoder(w).Encode(map[string]any{"model": model, "choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": tc.content}, "finish_reason": tc.finish}}})
					require.NoError(t, err)
				}))
				t.Cleanup(server.Close)
				return server
			}
			if tc.history {
				server := upstream(&first, tc.firstFails, "grok-4")
				mapping := map[string][]string{"grok-4": {"wrong-double-map"}, "alias": {"grok-4"}}
				if tc.historyModelRemoved {
					delete(mapping, "alias")
				}
				_, err = manager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "history", Name: "history", BaseURL: server.URL, ServiceType: "openai", APIKeys: []string{"test"}}, UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: mapping}})
				require.NoError(t, err)
				now := time.Now().UnixMilli()
				require.NoError(t, store.ApplyExtractBatch(ctx, []insights.ExtractedRequest{{SessionKey: "chat:history", RequestID: "history", StartedAt: now, Transcript: insights.BuildTranscript([]insights.Message{{Role: "user", Blocks: []insights.Block{{Kind: "text", Text: "历史输入"}}}}), Models: []insights.ModelObservation{{Kind: "chat", ChannelID: "history", ResolvedModel: "grok-4", RequestedModel: "alias", Success: true}}}}, insights.ExtractCursor{StartedAt: now, RequestID: "history"}))
			}
			server := upstream(&second, tc.secondFails, "grok-4")
			mapping := map[string][]string{"alias": {"gpt-5"}, "grok-4": {"gpt-5"}, "supported": {"grok-4"}}
			if tc.fallbackModelRemoved {
				delete(mapping, "supported")
			}
			_, err = manager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "fallback", Name: "fallback", BaseURL: server.URL, ServiceType: "openai", APIKeys: []string{"test"}}, UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: mapping}})
			require.NoError(t, err)
			call := newInsightsTextCaller(store, &llmgate.Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: manager, ChannelScheduler: sch})
			result, err := call(ctx, insights.TextRequest{Model: "grok-4", System: "test", Input: "ping", APIType: "insights_review", TimeoutSecs: 5, MaxTokens: 32})
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
			} else {
				require.NoError(t, err)
				require.Equal(t, "ok", result.Text)
			}
			require.Equal(t, tc.wantFirst, first.Load())
			require.Equal(t, tc.wantSecond, second.Load())
			require.Zero(t, unrelated.Load(), "不得向只配置其他模型的渠道试发请求")
		})
	}
}
