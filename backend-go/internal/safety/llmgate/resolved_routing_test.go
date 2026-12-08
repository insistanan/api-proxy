package llmgate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func TestCall_ResolvedModelHonorsMappingTargetChannel(t *testing.T) {
	manager, sch := newGateTestEnv(t)
	var mu sync.Mutex
	var sent []string
	for _, id := range []string{"target", "owner"} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			sent = append(sent, id)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, err := w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
			require.NoError(t, err)
		}))
		t.Cleanup(server.Close)
		upstream := config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: id, Name: id, BaseURL: server.URL, ServiceType: "openai", APIKeys: []string{"test"}}}
		upstream.Priority = 2
		if id == "owner" {
			upstream.Priority = 1
			upstream.ModelMapping = map[string][]string{"alias": {"gpt-5"}}
			upstream.ModelMappingChannels = map[string]map[string]string{"alias": {"gpt-5": "target"}}
		}
		_, err := manager.AddChannel("chat", upstream)
		require.NoError(t, err)
	}
	caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: manager, ChannelScheduler: sch}
	_, err := caller.Call(context.Background(), "", Prompt{Model: "gpt-5", ResolvedModel: true, SingleChannel: true, Messages: []PromptMessage{{Role: "user", Content: "ping"}}})
	require.NoError(t, err)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"target"}, sent)
}

func TestCall_ResolvedModelUsesConfiguredChannels(t *testing.T) {
	for _, tc := range []struct {
		name, channelID, messagesDefault, wantKind string
		messagesMapping                            map[string][]string
		responses, excludeResponses, wantError     bool
	}{
		{name: "gpt-only-in-responses", messagesDefault: "claude-sonnet", responses: true, wantKind: "responses"},
		{name: "mapping-without-default", messagesMapping: map[string][]string{"claude": {"claude-sonnet"}}, responses: true, wantKind: "responses"},
		{name: "unconfigured-passthrough", responses: true, wantKind: "responses"},
		{name: "source-alias-is-not-actual-model", messagesMapping: map[string][]string{"gpt-5": {"claude-sonnet"}}, responses: true, wantKind: "responses"},
		{name: "no-configured-channel", messagesDefault: "claude-sonnet", wantError: true},
		{name: "failed-responses-does-not-use-claude", messagesDefault: "claude-sonnet", responses: true, excludeResponses: true, wantError: true},
		{name: "stale-explicit-history", channelID: "messages", messagesDefault: "claude-sonnet", responses: true, wantError: true},
		{name: "explicit-responses", channelID: "responses", messagesDefault: "claude-sonnet", responses: true, wantKind: "responses"},
		{name: "gpt-configured-in-messages", messagesDefault: "gpt-5", responses: true, wantKind: "messages"},
		{name: "actual-mapping-target", messagesMapping: map[string][]string{"alias": {"gpt-5"}}, responses: true, wantKind: "messages"},
		{name: "wildcard-target", messagesMapping: map[string][]string{"*": {"gpt-5"}}, wantKind: "messages"},
		{name: "fallback-to-configured-messages", messagesDefault: "gpt-5", responses: true, excludeResponses: true, wantKind: "messages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manager, sch := newGateTestEnv(t)
			var mu sync.Mutex
			var sent []string
			for _, kind := range []string{"messages", "responses"} {
				if kind == "responses" && !tc.responses {
					continue
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var body struct {
						Model string `json:"model"`
					}
					require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
					require.Equal(t, "gpt-5", body.Model)
					mu.Lock()
					sent = append(sent, kind)
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					response := `{"id":"r1","object":"response","model":"gpt-5","status":"completed","output":[{"id":"m1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok","annotations":[]}]}]}`
					if kind == "messages" {
						require.Equal(t, "/v1/messages", r.URL.Path)
						response = `{"id":"m1","type":"message","role":"assistant","model":"gpt-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
					} else {
						require.Equal(t, "/v1/responses", r.URL.Path)
					}
					_, err := w.Write([]byte(response))
					require.NoError(t, err)
				}))
				t.Cleanup(server.Close)
				serviceType := "claude"
				routing := config.UpstreamModelRouting{DefaultModel: tc.messagesDefault, ModelMapping: tc.messagesMapping}
				if kind == "responses" {
					serviceType = "responses"
					routing = config.UpstreamModelRouting{ModelMapping: map[string][]string{"alias": {"gpt-5"}}}
				}
				_, err := manager.AddChannel(kind, config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: kind, Name: kind, BaseURL: server.URL, ServiceType: serviceType, APIKeys: []string{"test"}}, UpstreamModelRouting: routing})
				require.NoError(t, err)
			}
			prompt := Prompt{Model: "gpt-5", OverrideModel: true, ResolvedModel: true, SingleChannel: true, Stream: true, Messages: []PromptMessage{{Role: "user", Content: "ping"}}}
			if tc.channelID != "" {
				prompt.ChannelKind = scheduler.ChannelKind(tc.channelID)
			}
			if tc.excludeResponses {
				prompt.ExcludedChannels = []ChannelRef{{Kind: scheduler.ChannelKindResponses, ID: "responses"}}
			}
			caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: manager, ChannelScheduler: sch, TimeoutSecs: 5}
			result, err := caller.Call(context.Background(), tc.channelID, prompt)
			mu.Lock()
			defer mu.Unlock()
			if tc.wantError {
				require.Error(t, err)
				require.Empty(t, sent, "没有匹配模型的渠道时不得试发请求")
			} else {
				require.NoError(t, err)
				require.Equal(t, "ok", result.Text)
				require.Equal(t, []string{tc.wantKind}, sent)
			}
			for _, kind := range []scheduler.ChannelKind{scheduler.ChannelKindMessages, scheduler.ChannelKindResponses} {
				require.Zero(t, sch.GetChannelInFlight(kind, 0), "过滤和发送都不得泄漏许可")
			}
		})
	}
}
