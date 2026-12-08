package llmgate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func TestCall_ExcludedStableChannelAndResolvedModel(t *testing.T) {
	var excludedCalls atomic.Int32
	excluded := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { excludedCalls.Add(1); w.WriteHeader(500) }))
	defer excluded.Close()
	var receivedModel string
	working := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		receivedModel = body.Model
		w.Header().Set("Content-Type", "application/json")
		_, err := w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
		require.NoError(t, err)
	}))
	defer working.Close()
	manager, sch := newGateTestEnv(t)
	_, err := manager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "excluded", Name: "excluded", BaseURL: excluded.URL, ServiceType: "claude", APIKeys: []string{"key"}}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "fallback"}})
	require.NoError(t, err)
	_, err = manager.AddChannel("chat", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "working", Name: "working", BaseURL: working.URL, ServiceType: "openai", APIKeys: []string{"key"}}, UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "default", ModelMapping: map[string][]string{"actual-model": {"wrong-double-map"}, "alias": {"actual-model"}}}})
	require.NoError(t, err)
	caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: manager, ChannelScheduler: sch}
	result, err := caller.Call(context.Background(), "", Prompt{Model: "actual-model", OverrideModel: true, ResolvedModel: true, SingleChannel: true, ExcludedChannels: []ChannelRef{{Kind: scheduler.ChannelKindMessages, ID: "excluded"}}, Messages: []PromptMessage{{Role: "user", Content: "ping"}}})
	require.NoError(t, err)
	require.Equal(t, "ok", result.Text)
	require.Zero(t, excludedCalls.Load())
	require.Equal(t, "actual-model", receivedModel)
}
