package config

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
)

func TestPublishedConfig_ReadsAndKeyHealthDoNotWaitForWriteTransaction(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cm := &ConfigManager{keyRecoveryTime: time.Minute}
		channel := UpstreamConfig{UpstreamIdentity: UpstreamIdentity{ID: "first", BaseURL: "https://example.test", ServiceType: "openai", APIKeys: []string{"key"}}, UpstreamScheduling: UpstreamScheduling{MaxConcurrency: 1}}
		cm.publishConfigLocked(Config{Upstream: []UpstreamConfig{channel}, Settings: SettingsConfig{Gateway: DefaultGatewaySettings()}})
		cm.mu.Lock()
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = cm.GetConfig()
			_ = cm.GetGatewaySettings()
			_ = cm.GetContentSafetyConfig()
			_, _, _ = cm.GetChannelConfig("messages")
			_, _ = cm.FindChannelByID("first")
			_, _, _ = cm.CurrentChannelForModel("messages", "m")
			_, _ = cm.CatalogPoolSnapshot()
			_, _ = cm.CacheKeepaliveState()
			_ = cm.AcceptsCacheKeepalive("first", time.Now())
			_ = cm.ChannelAdmission(&channel)
			_ = cm.UpstreamRequestContext(upstreamcontrol.WithScope(context.Background()), &channel, "key")
			cm.MarkKeyAsFailed(&channel, "key", "test")
			_, _ = cm.GetNextAPIKey(&channel, nil, "test")
		}()
		synctest.Wait()
		select {
		case <-done:
		default:
			cm.mu.Unlock()
			t.Fatal("代理读取或失败 Key 状态仍等待写事务")
		}
		cm.mu.Unlock()
	})
}

func TestPublishedConfig_PromotionAndHistoricalCompletionDoNotMutateOldVersion(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	require.NoError(t, cm.SetChannelPromotionFor("messages", 0, time.Minute, 2))
	previous := cm.readSnapshot()
	cm.ConsumePromotionCount(0, "messages")
	require.Equal(t, 2, previous.config.Upstream[0].PromotionCount)
	require.Equal(t, 1, cm.GetConfig().Upstream[0].PromotionCount)
	cm.mu.Lock()
	candidate := cloneConfig(cm.config)
	candidate.HistoricalKeysPending = true
	cm.publishConfigLocked(candidate)
	previous = cm.readSnapshot()
	cm.config.HistoricalKeysPending = false
	cm.publishReadSnapshotLocked()
	cm.mu.Unlock()
	require.True(t, previous.config.HistoricalKeysPending)
	require.False(t, cm.GetConfig().HistoricalKeysPending)
}

func TestPublishedConfig_ConcurrentReadersSeeWholeVersions(t *testing.T) {
	cm := &ConfigManager{}
	cm.publishConfigLocked(Config{})
	var readers sync.WaitGroup
	stop := make(chan struct{})
	errors := make(chan bool, 1)
	for range 4 {
		readers.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				cfg := cm.GetConfig()
				if cfg.FuzzyModeEnabled != cfg.FuzzyModeByProtocol["messages"] {
					select {
					case errors <- true:
					default:
					}
					return
				}
			}
		})
	}
	for i := range 64 {
		value := i%2 == 0
		cm.mu.Lock()
		cm.publishConfigLocked(Config{FuzzyModeEnabled: value, FuzzyModeByProtocol: map[string]bool{"messages": value}})
		cm.mu.Unlock()
	}
	close(stop)
	readers.Wait()
	require.Empty(t, errors)
}
