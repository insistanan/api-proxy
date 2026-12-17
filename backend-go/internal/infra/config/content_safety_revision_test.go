package config

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPatchSettings_ContentSafetyRevisionPreventsStaleOverwrite(t *testing.T) {
	cm, err := NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })

	// 页签 A 读入当前内容安全设置与指纹
	initial := cm.GetSettings().ContentSafety
	revA, err := ContentSafetyFingerprint(initial)
	require.NoError(t, err)
	require.NotEmpty(t, revA)

	// 其他分类（网络设置）发生修改时，不影响内容安全指纹
	require.NoError(t, cm.PatchSettings(SettingsPatch{
		Network: &NetworkSettings{UpstreamProxyEnabled: false, UpstreamProxyURL: "http://127.0.0.1:7897"},
	}))
	unchanged, err := ContentSafetyFingerprint(cm.GetSettings().ContentSafety)
	require.NoError(t, err)
	require.Equal(t, revA, unchanged)

	// 页签 B（拦截记录页）通过一键放行追加一条规则
	added, err := cm.AddContentSafetyAllowlistEntry("sk-allowed-from-logs")
	require.NoError(t, err)
	require.True(t, added)
	revAfterLog, err := ContentSafetyFingerprint(cm.GetSettings().ContentSafety)
	require.NoError(t, err)
	require.NotEqual(t, revA, revAfterLog)

	// 页签 A 用旧指纹保存内容安全（改了无关的开关），必须以冲突拒绝，不覆盖页签 B 的放行规则
	draftA := initial
	draftA.Enabled = true
	err = cm.PatchSettings(SettingsPatch{
		ContentSafety:                 &draftA,
		ExpectedContentSafetyRevision: &revA,
	})
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrConfigConflict))
	require.Contains(t, cm.GetSettings().ContentSafety.Allowlist.Entries, "sk-allowed-from-logs")

	// 页签 A 刷新拿到最新指纹后再保存，允许写入
	refreshed := cm.GetSettings().ContentSafety
	refreshed.Enabled = true
	err = cm.PatchSettings(SettingsPatch{
		ContentSafety:                 &refreshed,
		ExpectedContentSafetyRevision: &revAfterLog,
	})
	require.NoError(t, err)
	require.True(t, cm.GetSettings().ContentSafety.Enabled)
	require.Contains(t, cm.GetSettings().ContentSafety.Allowlist.Entries, "sk-allowed-from-logs")
}
