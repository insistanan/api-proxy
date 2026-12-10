package config

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// 熔断开关默认开启，且与故障转移开关互不影响。
func TestCircuitBreakerDefaultsEnabledAndIndependent(t *testing.T) {
	cm, err := NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })

	require.True(t, cm.GetCircuitBreakerEnabledForProtocol("messages"))
	global, modes := cm.CircuitBreakerSnapshot()
	require.True(t, global)
	for _, kind := range ChannelKinds() {
		require.Truef(t, modes[kind], "%s 默认应启用熔断", kind)
	}
}

// 按协议关闭只影响该协议；未配置的协议继续回落到全局值。
func TestCircuitBreakerPerProtocolIsolation(t *testing.T) {
	cm, err := NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })

	require.NoError(t, cm.SetCircuitBreakerForProtocol("chat", false))
	require.False(t, cm.GetCircuitBreakerEnabledForProtocol("chat"))
	require.True(t, cm.GetCircuitBreakerEnabledForProtocol("messages"))
	require.True(t, cm.GetCircuitBreakerEnabledForProtocol("responses"))
	require.True(t, cm.GetFuzzyModeEnabledForProtocol("chat"), "关闭熔断不应影响故障转移")

	if err := cm.SetCircuitBreakerForProtocol("no-such-protocol", false); err == nil {
		t.Fatal("未知协议应被拒绝")
	}

	raw, err := json.Marshal(cm.GetConfig())
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	require.Equal(t, map[string]any{"chat": false}, decoded["circuitBreakerByProtocol"])
}

// 全局关闭会清除协议覆盖值，恢复全局语义。
func TestCircuitBreakerGlobalToggleResetsOverrides(t *testing.T) {
	cm, err := NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })

	require.NoError(t, cm.SetCircuitBreakerForProtocol("chat", false))
	require.NoError(t, cm.SetCircuitBreakerEnabled(false))
	global, modes := cm.CircuitBreakerSnapshot()
	require.False(t, global)
	for _, kind := range ChannelKinds() {
		require.Falsef(t, modes[kind], "%s 应跟随全局关闭", kind)
	}
}

// 旧配置缺少开关字段时按启用迁移，且第二次加载不再重复迁移。
func TestCircuitBreakerMigrationDefaultsEnabled(t *testing.T) {
	raw := []byte(`{"fuzzyModeEnabled":true,"settings":{"contentSafety":{}}}`)
	var candidate Config
	require.NoError(t, json.Unmarshal(raw, &candidate))
	for _, set := range candidate.channelSets() {
		*set.loadBalance = "failover"
		*set.pools = []ChannelPool{defaultChannelPool()}
	}
	needSave, err := applyConfigDefaultsTo(&candidate, raw)
	require.NoError(t, err)
	require.True(t, needSave)
	require.True(t, candidate.CircuitBreakerEnabled)

	saved, err := json.Marshal(candidate)
	require.NoError(t, err)
	again := cloneConfig(candidate)
	needSave, err = applyConfigDefaultsTo(&again, saved)
	require.NoError(t, err)
	require.False(t, needSave, "第二次加载不应再次触发迁移写入")
}
