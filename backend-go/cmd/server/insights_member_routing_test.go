package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/insights"
)

func TestInsightsMemberRouting_UsesSelectedScopeAndActualModel(t *testing.T) {
	for _, kind := range []string{"messages", "responses", "chat", "gemini"} {
		for _, scope := range []string{"protocol", "pool", "channel", "pool-failure", "missing-pool", "wrong-channel", "free-boundary"} {
			t.Run(kind+"/"+scope, func(t *testing.T) {
				_, manager, call := insightsTextTestEnv(t)
				pool, err := manager.CreateChannelPool(kind, config.ChannelPool{Name: "手动组", ModelMatcher: "unmatched"})
				require.NoError(t, err)
				var mu sync.Mutex
				var sent []string
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					var input struct {
						Model string `json:"model"`
					}
					require.NoError(t, json.NewDecoder(r.Body).Decode(&input))
					require.Equal(t, "custom-actual", input.Model, "手动模型不得再映射或被默认模型覆盖")
					id := r.Header.Get("Authorization")
					mu.Lock()
					sent = append(sent, id)
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					if scope == "pool-failure" {
						w.WriteHeader(http.StatusBadRequest)
						_, err := w.Write([]byte(`{"error":{"message":"rejected"}}`))
						require.NoError(t, err)
						return
					}
					_, err := w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
					require.NoError(t, err)
				}))
				t.Cleanup(server.Close)
				for _, id := range []string{"default", "first", "second"} {
					poolID := pool.ID
					if id == "default" {
						poolID = config.DefaultChannelPoolID
					}
					_, err := manager.AddChannel(kind, config.UpstreamConfig{
						UpstreamIdentity:     config.UpstreamIdentity{ID: id, Name: id, PoolID: poolID, BaseURL: server.URL, APIKeys: []string{id}, ServiceType: "openai"},
						UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "wrong-default", ModelMapping: map[string][]string{"custom-actual": {"wrong-mapped"}}},
					})
					require.NoError(t, err)
				}
				routing := insights.MemberRouting{Protocol: kind, Model: "custom-actual"}
				want := "Bearer second"
				switch scope {
				case "protocol":
					want = "Bearer default"
				case "pool", "pool-failure":
					routing.PoolID = pool.ID
				case "channel":
					routing.PoolID = pool.ID
					routing.ChannelID = "first"
					want = "Bearer first"
				case "missing-pool":
					routing.PoolID = "removed"
				case "wrong-channel":
					routing.PoolID = pool.ID
					routing.ChannelID = "default"
				case "free-boundary":
					routing.PoolID = config.FreeChannelPoolID
				}
				result, err := call(context.Background(), insights.TextRequest{Model: "old-history", Kind: "chat", Routing: routing, Input: "ping", TimeoutSecs: 5})
				mu.Lock()
				defer mu.Unlock()
				switch scope {
				case "pool-failure":
					require.Error(t, err)
					require.NotEmpty(t, sent)
					require.NotContains(t, sent, "Bearer default")
				case "missing-pool", "wrong-channel", "free-boundary":
					require.Error(t, err)
					require.Empty(t, sent)
				default:
					require.NoError(t, err)
					require.Equal(t, "ok", result.Text)
					require.Equal(t, []string{want}, sent)
				}
			})
		}
	}
}
