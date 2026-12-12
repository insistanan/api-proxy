package config

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDisabledConnections_PersistAndExcludeFromFailover(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	upstream := cm.GetConfig().Upstream[0]
	upstream.BaseURLs = []string{upstream.BaseURL, "https://backup.example.com"}
	upstream.DisabledBaseURLs = []string{upstream.BaseURL}
	upstream.DisabledAPIKeys = []string{"k1"}
	encoded, err := json.Marshal(upstream)
	require.NoError(t, err)
	var decoded UpstreamConfig
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	require.False(t, len(decoded.GetConfiguredBaseURLs()) != 2 || len(decoded.APIKeys) != 2, "禁用不应删除原配置")
	if got := decoded.GetAllBaseURLs(); !reflect.DeepEqual(got, []string{"https://backup.example.com"}) {
		t.Fatalf("禁用地址进入候选: %v", got)
	}
	require.False(t, decoded.GetEffectiveBaseURL() != "https://backup.example.com", "回退到禁用主地址")
	cm.keyRecoveryTime = time.Hour
	cm.MarkKeyAsFailed(&decoded, "k2", "test")
	key, err := cm.GetNextAPIKey(&decoded, nil, "test")
	require.False(t, err != nil || key != "k2", "恢复探测选到了禁用密钥: %q %v", key, err)
	decoded.DisabledAPIKeys = []string{"k1", "k2"}
	if _, err := cm.GetNextAPIKey(&decoded, nil, "test"); err == nil {
		t.Fatal("全禁用仍选到了密钥")
	}
	require.False(t, decoded.HasEnabledConnections(), "全禁用渠道仍然可调度")
	decoded.DisabledAPIKeys = nil
	decoded.DisabledBaseURLs = decoded.GetConfiguredBaseURLs()
	require.False(t, decoded.HasEnabledConnections() || decoded.GetEffectiveBaseURL() != "", "全禁用仍选到了地址")
}

func TestChannelHTTPVersion_PersistsAndRejectsInvalidUpdate(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	require.Equal(t, "http1", ChannelToDTO(&cm.GetConfig().Upstream[0], 0).HTTPVersion)
	update := func(version string) error {
		_, err := cm.UpdateChannel("messages", 0, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{HTTPVersion: &version}})
		return err
	}
	require.NoError(t, update("auto"))
	require.Error(t, update("unknown"))
	data, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	var saved Config
	require.NoError(t, json.Unmarshal(data, &saved))
	require.Equal(t, "auto", ChannelToDTO(&saved.Upstream[0], 0).HTTPVersion)
	require.NoError(t, update("http1"))
	channel := cm.GetConfig().Upstream[0]
	require.Equal(t, "http1", ChannelToDTO(&channel, 0).HTTPVersion)
}

func TestDisabledConnections_ManagementUpdatePersists(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	address := cm.GetConfig().Upstream[0].BaseURL
	_, err := cm.UpdateChannel("messages", 0, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{
		DisabledBaseURLs: []string{address}, DisabledAPIKeys: []string{"k1"},
	}})
	require.NoError(t, err)
	data, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	var saved Config
	require.NoError(t, json.Unmarshal(data, &saved))
	channel := &saved.Upstream[0]
	require.False(t, len(channel.GetAllBaseURLs()) != 0 || !reflect.DeepEqual(channel.GetEnabledAPIKeys(), []string{"k2"}), "禁用状态未持久化")
	dto := ChannelToDTO(channel, 0)
	require.False(t, !reflect.DeepEqual(dto.DisabledBaseURLs, []string{address}) || !reflect.DeepEqual(dto.DisabledAPIKeys, []string{"k1"}), "管理响应遗漏禁用状态")
	_, err = cm.UpdateChannel("messages", 0, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{
		DisabledBaseURLs: []string{}, DisabledAPIKeys: []string{},
	}})
	require.NoError(t, err)
	restored := cm.GetConfig().Upstream[0]
	require.False(t, !restored.HasEnabledConnections() || len(restored.GetEnabledAPIKeys()) != 2, "管理接口未恢复连接")
}

func BenchmarkHasEnabledConnections(b *testing.B) {
	for _, disabled := range []bool{false, true} {
		name := "all-enabled"
		upstream := UpstreamConfig{UpstreamIdentity: UpstreamIdentity{
			BaseURL: "https://example.com", BaseURLs: []string{"https://example.com", "https://backup.example.com"},
			APIKeys: []string{"k1", "k2"},
		}}
		if disabled {
			name = "first-disabled"
			upstream.DisabledBaseURLs = []string{upstream.BaseURL}
			upstream.DisabledAPIKeys = []string{"k1"}
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if !upstream.HasEnabledConnections() {
					b.Fatal("存在启用候选却不可调度")
				}
			}
		})
	}
}

func TestDisabledConnections_UpdateRestoreAndClone(t *testing.T) {
	upstream := UpstreamConfig{UpstreamIdentity: UpstreamIdentity{
		BaseURL: "https://example.com", APIKeys: []string{"k1", "k2"},
		DisabledBaseURLs: []string{"https://example.com/"}, DisabledAPIKeys: []string{"k1"},
	}}
	upstream.normalizeConnectionState()
	cloned := upstream.Clone()
	cloned.DisabledAPIKeys[0] = "k2"
	cloned.DisabledBaseURLs[0] = "https://other.example.com"
	require.False(t, upstream.DisabledAPIKeys[0] != "k1" || upstream.DisabledBaseURLs[0] != upstream.BaseURL, "副本修改污染原配置")
	_, err := applyCommonUpdates(&upstream, 0, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{
		DisabledBaseURLs: []string{}, DisabledAPIKeys: []string{},
	}}, "test")
	require.NoError(t, err)
	require.False(t, !upstream.HasEnabledConnections() || len(upstream.GetEnabledAPIKeys()) != 2, "清空禁用列表未恢复候选")
	upstream.DisabledAPIKeys = []string{"k1", "removed"}
	upstream.APIKeys = []string{"k2"}
	upstream.normalizeConnectionState()
	require.False(t, len(upstream.DisabledAPIKeys) != 0, "删除条目后残留禁用状态")
}
