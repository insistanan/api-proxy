package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"

	"github.com/stretchr/testify/require"
)

func TestDeleteChannelPoolDeletesAllMembersAtomically(t *testing.T) {
	for _, kind := range allChannelKinds {
		t.Run(kind, func(t *testing.T) {
			cm := newTransactionTestManager(t, kind)
			cs, err := cm.config.channelSetFor(kind)
			require.NoError(t, err)
			original := (*cs.upstreams)[1]
			for _, status := range []string{ChannelStatusActive, ChannelStatusSuspended, ChannelStatusDisabled, ChannelStatusDeprecated} {
				channel := (*cs.upstreams)[0]
				channel.ID = status
				channel.PoolID = "empty"
				channel.Status = status
				channel.ExcludeFromConversation = status == ChannelStatusDisabled
				channel.VisionCapable = channel.ExcludeFromConversation
				*cs.upstreams = append(*cs.upstreams, channel)
			}
			require.NoError(t, cm.SaveConfig())
			removed, err := cm.DeleteChannelPoolWithChannels(kind, "empty")
			require.NoError(t, err)
			require.False(t, len(removed) != 4, "removed = %d, want 4", len(removed))
			got, _, err := cm.GetChannelConfig(kind)
			require.NoError(t, err)
			require.True(t, reflect.DeepEqual(got[1], original), "其他渠道发生变化")
			for i, channel := range removed {
				require.False(t, channel.Index != i+2 || got[channel.Index].Status != ChannelStatusDeleted || len(got[channel.Index].APIKeys) != 0, "渠道未删除或索引发生变化: %+v", channel)
			}
			require.False(t, poolExists(cm.GetChannelPools(kind), "empty"), "分组未删除")
			data, err := os.ReadFile(cm.configFile)
			require.NoError(t, err)
			var persisted Config
			require.NoError(t, json.Unmarshal(data, &persisted))
			persistedSet, err := persisted.channelSetFor(kind)
			require.NoError(t, err)
			require.False(t, poolExists(*persistedSet.pools, "empty") || (*persistedSet.upstreams)[2].Status != ChannelStatusDeleted, "删除未完整落盘")
		})
	}
}

// 删除分组时：同组内部的图片理解引用随之消失；分组外的引用方必须被解除引用。
func TestDeleteChannelPoolVisionReferences(t *testing.T) {
	t.Run("external reference is detached", func(t *testing.T) {
		cm := newTransactionTestManager(t, "messages")
		cm.config.Upstream[0].PoolID = "empty"
		cm.config.ChatUpstream = []UpstreamConfig{{UpstreamIdentity: UpstreamIdentity{ID: "owner", Name: "owner", BaseURL: "https://example.test"}, UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusSuspended, MaxConcurrency: upstreamcontrol.DefaultConcurrency}, UpstreamVision: UpstreamVision{VisionCapable: true, VisionLayerEnabled: true, VisionLayerChannelID: "first", VisionLayerModel: "vision-model"}}}
		require.NoError(t, cm.DeleteChannelPool("messages", "empty"))
		owner := cm.config.ChatUpstream[0]
		require.False(t, owner.VisionCapable || owner.VisionLayerEnabled || owner.VisionLayerChannelID != "" || owner.VisionLayerModel != "", "引用方仍保留图片理解配置: %+v", owner)
	})
	t.Run("internal reference is allowed", func(t *testing.T) {
		cm := newTransactionTestManager(t, "messages")
		for i := range cm.config.Upstream {
			cm.config.Upstream[i].PoolID = "empty"
		}
		cm.config.Upstream[0].VisionLayerEnabled = true
		cm.config.Upstream[0].VisionLayerChannelID = "second"
		require.NoError(t, cm.DeleteChannelPool("messages", "empty"))
		for _, channel := range cm.config.Upstream {
			require.False(t, channel.Status != ChannelStatusDeleted, "同组渠道未全部删除")
		}
	})
}

func TestSelectChannelPoolRouting(t *testing.T) {
	t.Run("longest matcher wins", func(t *testing.T) {
		pools := []ChannelPool{
			defaultChannelPool(),
			{ID: "claude", Name: "Claude", ModelMatcher: "claude", Priority: 2},
			{ID: "sonnet", Name: "Sonnet", ModelMatcher: "claude-sonnet", Priority: 3},
		}
		selected, err := SelectChannelPool(pools, "CLAUDE-SONNET-4")
		require.NoError(t, err, "SelectChannelPool() error = %v", err)
		require.False(t, selected.ID != "sonnet", "SelectChannelPool() ID = %q, want sonnet", selected.ID)
	})

	t.Run("route returns matched then fallback", func(t *testing.T) {
		pools := []ChannelPool{
			{ID: "gpt", Name: "GPT", ModelMatcher: "gpt", Priority: 1},
			defaultChannelPool(),
		}
		route, err := SelectChannelPoolRoute(pools, "gpt-5.4")
		require.NoError(t, err, "SelectChannelPoolRoute() error = %v", err)
		require.False(t, len(route) != 2 || route[0].ID != "gpt" || route[1].ID != DefaultChannelPoolID, "SelectChannelPoolRoute() = %#v", route)
		route, err = SelectChannelPoolRoute(pools, "claude-sonnet")
		require.NoError(t, err, "SelectChannelPoolRoute() fallback error = %v", err)
		require.False(t, len(route) != 1 || route[0].ID != DefaultChannelPoolID, "SelectChannelPoolRoute() fallback = %#v", route)
	})
}

func TestNormalizeChannelPoolsRejectsWildcardOutsideFallbackGroup(t *testing.T) {
	pools := []ChannelPool{
		defaultChannelPool(),
		{ID: "other", Name: "Other", ModelMatcher: "*", Priority: 2},
	}
	if _, err := normalizeChannelPools(pools); err == nil {
		t.Fatal("normalizeChannelPools() error = nil")
	}
}

func TestNormalizeUpstreamPrioritiesScopesByPool(t *testing.T) {
	upstreams := []UpstreamConfig{
		{UpstreamIdentity: UpstreamIdentity{ID: "default-2", PoolID: DefaultChannelPoolID}, UpstreamScheduling: UpstreamScheduling{Priority: 2}},
		{UpstreamIdentity: UpstreamIdentity{ID: "default-1", PoolID: DefaultChannelPoolID}, UpstreamScheduling: UpstreamScheduling{Priority: 1}},
		{UpstreamIdentity: UpstreamIdentity{ID: "gpt-2", PoolID: "gpt"}, UpstreamScheduling: UpstreamScheduling{Priority: 2}},
		{UpstreamIdentity: UpstreamIdentity{ID: "gpt-1", PoolID: "gpt"}, UpstreamScheduling: UpstreamScheduling{Priority: 1}},
		{UpstreamIdentity: UpstreamIdentity{ID: "vision", PoolID: "gpt"}, UpstreamScheduling: UpstreamScheduling{Priority: 9, ExcludeFromConversation: true}},
	}

	normalizeUpstreamPriorities(upstreams)
	if upstreams[0].Priority != 2 || upstreams[1].Priority != 1 {
		t.Fatalf("default pool priorities = [%d, %d], want [2, 1]", upstreams[0].Priority, upstreams[1].Priority)
	}
	if upstreams[2].Priority != 2 || upstreams[3].Priority != 1 {
		t.Fatalf("gpt pool priorities = [%d, %d], want [2, 1]", upstreams[2].Priority, upstreams[3].Priority)
	}
	require.False(t, upstreams[4].Priority != 1, "public vision priority = %d, want 1", upstreams[4].Priority)
}

func TestSaveChannelPoolLayoutMovesAndReordersChannels(t *testing.T) {
	manager := &ConfigManager{
		configFile: filepath.Join(t.TempDir(), "config.json"),
		config: Config{
			Settings: SettingsConfig{Gateway: DefaultGatewaySettings(), ContentSafety: DefaultContentSafetyConfig()},
			MessagePools: []ChannelPool{
				{ID: "gpt", Name: "GPT", ModelMatcher: "gpt", Priority: 1},
				defaultChannelPool(),
			},
			Upstream: []UpstreamConfig{
				{UpstreamIdentity: UpstreamIdentity{ID: "a", Name: "A", PoolID: DefaultChannelPoolID}, UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusActive, Priority: 1, MaxConcurrency: upstreamcontrol.DefaultConcurrency}},
				{UpstreamIdentity: UpstreamIdentity{ID: "b", Name: "B", PoolID: DefaultChannelPoolID}, UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusActive, Priority: 2, MaxConcurrency: upstreamcontrol.DefaultConcurrency}},
				{UpstreamIdentity: UpstreamIdentity{ID: "c", Name: "C", PoolID: "gpt"}, UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusSuspended, Priority: 1, MaxConcurrency: upstreamcontrol.DefaultConcurrency}},
				{UpstreamIdentity: UpstreamIdentity{ID: "disabled", Name: "Disabled", PoolID: "gpt"}, UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusDisabled, Priority: 2, MaxConcurrency: upstreamcontrol.DefaultConcurrency}},
			},
		},
	}

	for i := range manager.config.Upstream {
		manager.config.Upstream[i].BaseURL = "https://example.test"
	}
	err := manager.SaveChannelPoolLayout("messages", []ChannelPoolLayout{
		{PoolID: "gpt", ChannelIDs: []string{"a", "c"}},
		{PoolID: DefaultChannelPoolID, ChannelIDs: []string{"b"}},
	})
	require.NoError(t, err, "SaveChannelPoolLayout() error = %v", err)

	got := manager.config.Upstream
	require.False(t, got[0].PoolID != "gpt" || got[0].Priority != 1, "moved channel = %#v, want pool gpt priority 1", got[0])
	require.False(t, got[2].PoolID != "gpt" || got[2].Priority != 2, "gpt tail channel = %#v, want priority 2", got[2])
	require.False(t, got[3].Priority != 3, "disabled channel priority = %d, want 3", got[3].Priority)
	require.False(t, got[1].PoolID != DefaultChannelPoolID || got[1].Priority != 1, "default channel = %#v, want default priority 1", got[1])
}

func TestEnsurePoolsAndAssignmentsMigratesLegacyWildcardGroup(t *testing.T) {
	pools := []ChannelPool{
		{ID: DefaultChannelPoolID, Name: "GPT", ModelMatcher: "gpt", Priority: 1},
		{ID: "legacy-fallback", Name: "旧兜底", ModelMatcher: "*", Priority: 2},
	}
	upstreams := []UpstreamConfig{
		{UpstreamIdentity: UpstreamIdentity{Name: "gpt-channel", PoolID: DefaultChannelPoolID}},
		{UpstreamIdentity: UpstreamIdentity{Name: "fallback-channel", PoolID: "legacy-fallback"}},
	}

	normalized, changed, err := ensurePoolsAndAssignments(pools, upstreams)
	require.NoError(t, err, "ensurePoolsAndAssignments() error = %v", err)
	require.True(t, changed, "ensurePoolsAndAssignments() changed = false, want true")
	require.False(t, normalized[0].ID != "legacy-fallback" || normalized[0].Name != "GPT" || normalized[0].ModelMatcher != "gpt", "migrated matched group = %#v", normalized[0])
	require.False(t, normalized[1].ID != DefaultChannelPoolID || normalized[1].Name != FallbackChannelPoolName || normalized[1].ModelMatcher != "*", "migrated fallback group = %#v", normalized[1])
	require.False(t, upstreams[0].PoolID != "legacy-fallback" || upstreams[1].PoolID != DefaultChannelPoolID, "migrated assignments = %#v", upstreams)
}

func TestValidateAllVisionLayerConfigsChecksDependents(t *testing.T) {
	upstreams := []UpstreamConfig{
		{UpstreamIdentity: UpstreamIdentity{ID: "text", Name: "text", PoolID: "pool-a"}, UpstreamScheduling: UpstreamScheduling{ExcludeFromConversation: false}, UpstreamVision: UpstreamVision{VisionLayerEnabled: true, VisionLayerChannelID: "vision"}},
		{UpstreamIdentity: UpstreamIdentity{ID: "vision", Name: "vision", PoolID: "pool-b"}, UpstreamScheduling: UpstreamScheduling{Status: ChannelStatusActive}, UpstreamVision: UpstreamVision{VisionCapable: true}},
	}

	cfg := Config{Upstream: upstreams}

	require.Error(t, validateAllVisionLayerConfigs(&cfg), "validateAllVisionLayerConfigs() error = nil")

	upstreams[1].ExcludeFromConversation = true
	cfg.Upstream = upstreams
	require.NoError(t, validateAllVisionLayerConfigs(&cfg), "public vision channel should be valid")
}

// 多渠道模式密钥降级必须按实际 kind 写入对应渠道池，不能跨协议写错。
func TestMoveAPIKeyToBottomForKindWritesCorrectPool(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "config.json")
	require.NoError(t, os.WriteFile(configFile, []byte(`{
		"chatUpstream": [{
			"name": "chat-ch",
			"baseUrl": "https://chat.example.com",
			"apiKeys": ["key-a", "key-b"],
			"status": "active"
		}],
		"upstream": [{
			"name": "msg-ch",
			"baseUrl": "https://msg.example.com",
			"apiKeys": ["msg-key"],
			"status": "active"
		}]
	}`), 0644), "写入配置失败")

	cm, err := NewConfigManager(configFile)
	require.NoError(t, err, "NewConfigManager() error = %v", err)
	defer cm.Close()

	require.NoError(t, cm.MoveAPIKeyToBottomForKind("chat", 0, "key-a"), "MoveAPIKeyToBottomForKind() error =")

	cfg := cm.GetConfig()
	if got, want := cfg.ChatUpstream[0].APIKeys[0], "key-b"; got != want {
		t.Fatalf("chat 池降级后首位应为 %q，得到 %q", want, got)
	}
	if got, want := len(cfg.Upstream[0].APIKeys), 1; got != want || cfg.Upstream[0].APIKeys[0] != "msg-key" {
		t.Fatalf("messages 池不应被跨池污染: %v", cfg.Upstream[0].APIKeys)
	}
}
