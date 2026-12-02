package proxycore

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func TestNativeCompaction_KeepsActualModelAfterMappingFailover(t *testing.T) {
	env := newHealthAttemptEnv(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	attempt := newHealthAttempt(env, server.URL, []string{"key"})
	protocol := "claude"
	_, err := env.cfgManager.UpdateChannel("messages", 0, config.UpstreamUpdate{
		ServiceType: &protocol, ModelMapping: map[string][]string{"test-model": {"A", "B"}},
	})
	require.NoError(t, err)
	channels, _, err := env.cfgManager.GetChannelConfig("messages")
	require.NoError(t, err)
	up := channels[0]
	dbPath := filepath.Join(t.TempDir(), "conversations.db")
	registry, err := conversation.NewPersistentRegistry(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, registry.Stop()) })
	env.channelScheduler.SetConversationRegistry(registry)
	record, err := registry.ObserveRequestWithError(context.Background(), conversation.Observation{APIKind: "messages", Model: "test-model"})
	require.NoError(t, err)
	main := attempt
	main.Upstream = up.Clone()
	main.Upstream.DefaultModel = "B"
	main.LogContext.Model, main.LogContext.ConversationID = "test-model", record.ID
	mainResult := main.TryWithModelMappingFailover()
	require.NoError(t, mainResult.LastError)
	require.Equal(t, channelHealthSuccess, mainResult.Health)
	registry.MarkAttempt(record.ID, "messages", 0, up.Name, "test-model", "A", false)
	registry.MarkFailure(record.ID, "messages", "后续尝试失败")
	registry.MarkComplete(record.ID, "messages")
	require.NoError(t, registry.Stop())
	restored, err := conversation.NewPersistentRegistry(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, restored.Stop()) })
	env.channelScheduler.SetConversationRegistry(restored)
	attempt.Context = newAttemptTestContext(context.Background())
	body := []byte(`{"model":"test-model","compaction":{"type":"summarize"},"messages":[{"role":"user","content":"历史"}]}`)
	_, err = BindCompactionRequest(attempt.Context, "messages", body)
	require.NoError(t, err)
	owner, _, err := ResolveCompactionSource(attempt.Context, env.cfgManager, env.channelScheduler, scheduler.ChannelKindMessages, body, "test-model", record.ID)
	require.NoError(t, err)
	require.Equal(t, up.ID, owner.ID)
	// 获取许可会重新读取渠道，不能丢掉主会话的实际模型。
	selection, err := env.channelScheduler.SelectMappedChannel(scheduler.ChannelKindMessages, owner.ID)
	require.NoError(t, err)
	defer selection.Permit.Release()
	attempt.Upstream, attempt.Permit = selection.Upstream, selection.Permit
	actual := ""
	attempt.BuildRequest = func(_ *gin.Context, candidate *config.UpstreamConfig, _ string) (*http.Request, error) {
		actual = config.ResolveUpstreamModel(attempt.RequestedModel, candidate)
		return nil, errors.New("测试在发送前结束")
	}
	result := attempt.TryWithModelMappingFailover()
	require.Equal(t, "B", actual)
	require.ErrorContains(t, result.LastError, "测试在发送前结束")
	channels, _, err = env.cfgManager.GetChannelConfig("messages")
	require.NoError(t, err)
	require.Equal(t, up.ModelMapping, channels[0].ModelMapping)
	require.Empty(t, channels[0].DefaultModel)
}
