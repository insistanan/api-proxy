package proxycore

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/routing/intent"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func TestNativeCompaction_KeepsActualModelAfterMappingFailover(t *testing.T) {
	for _, tc := range []struct {
		name, observed, committed, want string
	}{
		{name: "沿用观测模型", observed: "B", want: "B"},
		{name: "优先已交付模型", observed: "A", committed: "B", want: "B"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newHealthAttemptEnv(t)
			attempt := newHealthAttempt(env, "https://unused.invalid", []string{"key"})
			protocol := "claude"
			_, err := env.cfgManager.UpdateChannel("messages", 0, config.UpstreamUpdate{
				ServiceType: &protocol, ModelMapping: map[string][]string{"test-model": {"A", "B"}},
			})
			require.NoError(t, err)
			channels, _, err := env.cfgManager.GetChannelConfig("messages")
			require.NoError(t, err)
			up := channels[0]
			registry := conversation.NewRegistry()
			t.Cleanup(func() { require.NoError(t, registry.Stop()) })
			env.channelScheduler.SetConversationRegistry(registry)
			record, err := registry.ObserveRequestWithError(context.Background(), conversation.Observation{APIKind: "messages", Model: "test-model"})
			require.NoError(t, err)
			registry.MarkAttempt(record.ID, "messages", 0, up.Name, "test-model", tc.observed, false)
			registry.MarkComplete(record.ID, "messages")
			body := []byte(`{"model":"test-model","compaction":{"type":"summarize"},"messages":[{"role":"user","content":"历史"}]}`)
			_, err = BindCompactionRequest(attempt.Context, "messages", body)
			require.NoError(t, err)
			if tc.committed != "" {
				cfg := config.DefaultIntentRouting()
				cfg.Enabled = true
				cfg.Routes = []config.IntentRoute{{ID: "task", PoolID: "default", Patterns: []string{"任务"}}}
				require.NoError(t, env.cfgManager.UpdateIntentRouting("messages", cfg))
				service, err := intent.New(env.cfgManager, nil, filepath.Join(t.TempDir(), "intent.db"), nil)
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, service.Close()) })
				ctx, release, err := service.Begin(context.Background(), "messages", record.ID, "main", []byte(`{"input":"任务"}`), "")
				require.NoError(t, err)
				require.NoError(t, intent.TurnFrom(ctx).CommitTarget(&up, "key", tc.committed))
				require.NoError(t, intent.TurnFrom(ctx).Complete(true))
				release()
				ctx, release, err = service.BeginProtocolControl(context.Background(), "messages", record.ID, "compact", body)
				require.NoError(t, err)
				defer release()
				attempt.Context.Request = attempt.Context.Request.WithContext(ctx)
			}
			owner, _, err := ResolveCompactionSource(attempt.Context, env.cfgManager, env.channelScheduler, scheduler.ChannelKindMessages, body, "test-model", record.ID)
			require.NoError(t, err)
			// 获取许可会重新读取渠道，不能丢掉主会话的实际模型。
			selection, err := env.channelScheduler.SelectMappedChannel(scheduler.ChannelKindMessages, owner.ID)
			require.NoError(t, err)
			defer selection.Permit.Release()
			attempt.Upstream, attempt.Permit = selection.Upstream, selection.Permit
			actual := ""
			attempt.BuildRequest = func(_ *gin.Context, candidate *config.UpstreamConfig, _ string) (*http.Request, error) {
				actual = config.ResolveUpstreamModel(attempt.RequestedModel, candidate)
				return nil, &intent.HistoryError{Message: "测试在发送前结束"}
			}
			result := attempt.TryWithModelMappingFailover()
			require.Equal(t, tc.want, actual)
			require.ErrorContains(t, result.LastError, "测试在发送前结束")
			channels, _, err = env.cfgManager.GetChannelConfig("messages")
			require.NoError(t, err)
			require.Equal(t, up.ModelMapping, channels[0].ModelMapping)
			require.Empty(t, channels[0].DefaultModel)
		})
	}
}
