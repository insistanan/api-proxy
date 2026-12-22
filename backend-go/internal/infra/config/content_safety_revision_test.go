package config

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCommandReviewSnapshot_IsolatesRuleEditsAndKeepsPublishedAI(t *testing.T) {
	cm := newTransactionTestManager(t, "chat")
	settings := cm.GetSettings()
	settings.ContentSafety.DangerousCmd.EnabledRules = []string{DangerousCmdRuleDestructive}
	// 全量保存允许空协议；缓存键沿用已发布值，不能额外补成 chat。
	settings.AI = GlobalAISettings{Model: "review-v1"}
	require.NoError(t, cm.UpdateSettings(settings))

	initial := cm.GetCommandReviewSnapshot()
	require.Equal(t, settings.ContentSafety.Enabled, initial.SafetyEnabled)
	require.Equal(t, settings.ContentSafety.DangerousCmd, initial.Command)
	require.Equal(t, settings.AI, initial.AI)
	initial.Command.EnabledRules[0] = DangerousCmdRuleDownloadExecute
	require.Equal(t, settings.ContentSafety.DangerousCmd, cm.GetCommandReviewSnapshot().Command)

	ai := GlobalAISettings{Protocol: "chat", Model: "review-v2"}
	require.NoError(t, cm.PatchSettings(SettingsPatch{AI: &ai}))
	current := cm.GetCommandReviewSnapshot()
	require.Equal(t, []string{DangerousCmdRuleDestructive}, current.Command.EnabledRules)
	require.Equal(t, "review-v1", initial.AI.Model)
	require.Equal(t, ai, current.AI)
}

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
