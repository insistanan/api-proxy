package proxycore

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestRunProxyRequest_BranchCapacityRespectsFailoverSwitch(t *testing.T) {
	for _, kind := range []scheduler.ChannelKind{scheduler.ChannelKindMessages, scheduler.ChannelKindResponses} {
		for _, fuzzy := range []bool{false, true} {
			for _, explicit := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/fuzzy=%t/explicit=%t", kind, fuzzy, explicit), func(t *testing.T) {
					env := newRunProxyTestEnv(t, scheduler.ChannelKindResponses)
					require.NoError(t, env.cfgManager.SetFuzzyModeForProtocol(string(kind), fuzzy))
					server := newRecordingUpstreamServer(t, nil)
					for _, name := range []string{"backup", "primary"} {
						_, err := env.cfgManager.AddChannel(string(kind), config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
							Name: name, BaseURL: server.URL(), APIKeys: []string{name + "-key"},
						}})
						require.NoError(t, err)
					}
					primary, primaryIndex, err := env.cfgManager.GetCurrentUpstreamWithIndexForModelForKind(string(kind), "test-model")
					require.NoError(t, err)
					limit := primary.BranchConcurrencyLimit()
					for i := 0; i < limit; i++ {
						release, err := env.channelScheduler.AdmitChannelConversation(context.Background(), kind, primary.ID, fmt.Sprintf("busy-%d", i), "branch", limit)
						require.NoError(t, err)
						defer release()
					}
					// 排满等待队列，新请求才会得到容量错误。
					queueCtx, stopQueue := context.WithCancel(context.Background())
					defer stopQueue()
					for i := 0; i < limit; i++ {
						go func() {
							if release, err := env.channelScheduler.AdmitChannelConversation(queueCtx, kind, primary.ID, fmt.Sprintf("queued-%d", i), "branch", limit); err == nil {
								release()
							}
						}()
					}
					require.Eventually(t, func() bool { return env.channelScheduler.ActiveChannelActivity(kind, primary.ID).Queued == limit }, time.Second, time.Millisecond)
					recorder := &specRecorder{}
					spec := recorder.newSpec()
					spec.Kind = kind
					body := `{"model":"test-model","conversation_id":"new-conversation"}`
					if explicit {
						body = fmt.Sprintf(`{"model":"test-model","conversation_id":"new-conversation","metadata":{"channel_index":%d}}`, primaryIndex)
					}
					response := performRunProxyRequest(t, env, spec, body, "test-access-key")
					if fuzzy && !explicit {
						require.Equal(t, http.StatusOK, response.Code, response.Body.String())
						require.Equal(t, []string{"backup-key"}, server.receivedKeys())
					} else {
						require.Equal(t, http.StatusServiceUnavailable, response.Code, response.Body.String())
						require.Contains(t, response.Body.String(), "channel_branch_capacity_exceeded")
						require.Empty(t, server.receivedKeys(), "关闭故障转移后不得请求备用渠道")
					}
				})
			}
		}
	}
}

func BenchmarkChannelCapacityFailoverDisabled(b *testing.B) {
	previous := log.Writer()
	log.SetOutput(io.Discard)
	defer log.SetOutput(previous)
	manager, err := config.NewConfigManager(filepath.Join(b.TempDir(), "config.json"))
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := manager.Close(); err != nil {
			b.Fatal(err)
		}
	}()
	for _, name := range []string{"first", "second"} {
		_, err := manager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
			Name: name, BaseURL: "https://example.com", APIKeys: []string{"fixture"},
		}})
		if err != nil {
			b.Fatal(err)
		}
	}
	sch := scheduler.NewChannelScheduler(manager, map[scheduler.ChannelKind]*metrics.MetricsManager{scheduler.ChannelKindMessages: metrics.NewMetricsManager()}, nil, nil)
	defer sch.Stop()
	ctx := newAttemptTestContext(context.Background())
	env := &config.EnvConfig{LogLevel: "error"}
	attempt := func(*scheduler.SelectionResult) UpstreamAttemptResult {
		return UpstreamAttemptResult{Health: channelHealthNeutral, LastError: scheduler.ErrBranchCapacity}
	}
	failed := func(*ProxyContext, *FailoverError, error) {}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		HandleMultiChannelFailover(ctx, env, sch, scheduler.ChannelKindMessages, "Messages", "", "model", false, attempt, nil, failed)
	}
}

func TestMultiChannelBranchCapacityRespectsFailoverSwitch(t *testing.T) {
	for _, fuzzy := range []bool{false, true} {
		env := newRunProxyTestEnv(t)
		addTestUpstream(t, env, "first", "https://first.example", "first-key")
		addTestUpstream(t, env, "second", "https://second.example", "second-key")
		calls := 0
		HandleMultiChannelFailover(newAttemptTestContext(context.Background()), env.envCfg, env.channelScheduler, scheduler.ChannelKindMessages, "Messages", "", "model", fuzzy,
			func(*scheduler.SelectionResult) UpstreamAttemptResult {
				calls++
				return UpstreamAttemptResult{Health: channelHealthNeutral, LastError: scheduler.ErrBranchCapacity}
			}, nil, nil)
		want := 1
		if fuzzy {
			want = 2
		}
		require.Equal(t, want, calls, "fuzzy=%t", fuzzy)
	}
}
