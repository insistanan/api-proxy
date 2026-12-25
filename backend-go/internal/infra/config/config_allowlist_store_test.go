package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func TestAllowlistCommit_EntriesOnlyAndMixedChanges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	store, err := sensitive.NewAllowlistStore(filepath.Join(dir, "rules.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	open := func() *config.ConfigManager {
		t.Helper()
		cm, err := config.NewConfigManager(path)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, cm.Close()) })
		cm.SetAllowlistStore(store)
		require.NoError(t, cm.SyncAllowlistEntries())
		return cm
	}
	read := func(file string) string {
		t.Helper()
		data, err := os.ReadFile(file)
		require.NoError(t, err)
		return string(data)
	}
	cm := open()
	original := read(path)
	safety := cm.GetContentSafetyConfig()
	before, err := config.ContentSafetyFingerprint(safety)
	require.NoError(t, err)
	added, err := cm.AddContentSafetyAllowlistEntry("example-entry", config.AllowlistAddOptions{ExpectedContentSafetyRevision: before})
	require.NoError(t, err)
	require.True(t, added.Added)
	require.Equal(t, original, read(path))
	duplicate, err := cm.AddContentSafetyAllowlistEntry("example-entry", config.AllowlistAddOptions{})
	require.NoError(t, err)
	require.False(t, duplicate.Added)
	require.True(t, duplicate.AlreadyExists)
	require.Equal(t, original, read(path))
	require.ErrorIs(t, cm.PatchSettings(config.SettingsPatch{ContentSafety: &safety, ExpectedContentSafetyRevision: &before}), config.ErrConfigConflict)
	safety = cm.GetContentSafetyConfig()
	safety.Allowlist.Patterns = []string{"example-*"}
	require.NoError(t, cm.PatchSettings(config.SettingsPatch{ContentSafety: &safety}))
	require.Equal(t, original, read(path))
	stored, err := store.LoadAllowlist()
	require.NoError(t, err)
	require.Contains(t, stored.Entries, "example-entry")
	require.Equal(t, safety.Allowlist.Patterns, stored.Patterns)

	safety.Allowlist.Enabled = false
	require.NoError(t, cm.PatchSettings(config.SettingsPatch{ContentSafety: &safety}))
	confirm, err := cm.AddContentSafetyAllowlistEntry("other-entry", config.AllowlistAddOptions{EnableAllowlist: true, RequireConfirmation: true})
	require.ErrorIs(t, err, config.ErrAllowlistEnableConfirm)
	require.NotEmpty(t, confirm.ConfirmationRevision)
	_, err = cm.AddContentSafetyAllowlistEntry("other-entry", config.AllowlistAddOptions{EnableAllowlist: true, ExpectedContentSafetyRevision: confirm.ConfirmationRevision})
	require.NoError(t, err)
	exported, err := cm.ExportConfig()
	require.NoError(t, err)
	backups, err := filepath.Glob(filepath.Join(dir, "backups", "config-*"))
	require.NoError(t, err)
	require.NotEmpty(t, backups)
	for _, value := range []string{"example-entry", "example-*", "other-entry"} {
		require.NotContains(t, string(exported), value)
		for _, file := range append(backups, path) {
			require.NotContains(t, read(file), value)
		}
	}
	want := cm.GetContentSafetyConfig().Allowlist
	require.True(t, want.Enabled)
	require.Contains(t, want.Entries, "other-entry")
	require.NoError(t, cm.Close())
	cm = open()
	require.Equal(t, want, cm.GetContentSafetyConfig().Allowlist)
	require.NoError(t, store.Close())
	_, err = cm.AddContentSafetyAllowlistEntry("not-saved", config.AllowlistAddOptions{})
	require.ErrorIs(t, err, sensitive.ErrAllowlistStoreClosed)
	require.False(t, config.IsCommittedError(err))
	require.Equal(t, want, cm.GetContentSafetyConfig().Allowlist)
}

type failOnReplaceAllowlistStore struct {
	entries   []string
	patterns  []string
	failNext  int
	err       error
	onReplace func()
}

func (s *failOnReplaceAllowlistStore) LoadAllowlist() (config.AllowlistEntrySnapshot, error) {
	return config.AllowlistEntrySnapshot{
		Entries:  append([]string(nil), s.entries...),
		Patterns: append([]string(nil), s.patterns...),
	}, nil
}

func (s *failOnReplaceAllowlistStore) ReplaceAllowlist(entries, patterns []string) error {
	if s.failNext > 0 {
		s.failNext--
		return s.err
	}
	s.entries = append([]string(nil), entries...)
	s.patterns = append([]string(nil), patterns...)
	if s.onReplace != nil {
		hook := s.onReplace
		s.onReplace = nil
		hook()
	}
	return nil
}

func TestAllowlistMixedSave_DisablingWithInvalidDraftCommitsConfigBeforeSQLite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	store := &failOnReplaceAllowlistStore{entries: []string{"existing-entry"}}
	cm, err := config.NewConfigManager(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })
	cm.SetAllowlistStore(store)
	require.NoError(t, cm.SyncAllowlistEntries())

	// 先启用放行列表
	safety := cm.GetContentSafetyConfig()
	safety.Enabled = true
	safety.Allowlist.Enabled = true
	require.NoError(t, cm.PatchSettings(config.SettingsPatch{ContentSafety: &safety}))

	// 关闭放行列表并写入未通过启用态校验的草稿模式 "*"；模拟 SQLite 写入失败。
	store.failNext = 1
	store.err = sensitive.ErrAllowlistStoreClosed
	safety = cm.GetContentSafetyConfig()
	beforeEntries := append([]string(nil), safety.Allowlist.Entries...)
	safety.Allowlist.Enabled = false
	safety.Allowlist.Patterns = []string{"*"}
	err = cm.PatchSettings(config.SettingsPatch{ContentSafety: &safety})
	require.ErrorIs(t, err, sensitive.ErrAllowlistStoreClosed)
	require.True(t, config.IsCommittedError(err))

	// 主配置已落盘关闭开关，SQLite 仍保留旧规则，内存快照与二者一致且重启可正常加载。
	got := cm.GetContentSafetyConfig().Allowlist
	require.False(t, got.Enabled)
	require.Equal(t, beforeEntries, got.Entries)
	require.Empty(t, got.Patterns)
	require.NoError(t, cm.Close())

	reopened, err := config.NewConfigManager(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	reopened.SetAllowlistStore(store)
	require.NoError(t, reopened.SyncAllowlistEntries())
	require.False(t, reopened.GetContentSafetyConfig().Allowlist.Enabled)
}

func TestAllowlistRollbackFailure_NeverEnablesUncommittedSwitchInMemory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	store := &failOnReplaceAllowlistStore{}
	cm, err := config.NewConfigManager(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })
	cm.SetAllowlistStore(store)
	require.NoError(t, cm.SyncAllowlistEntries())

	safety := cm.GetContentSafetyConfig()
	safety.Enabled = true
	safety.Allowlist.Enabled = false
	require.NoError(t, cm.PatchSettings(config.SettingsPatch{ContentSafety: &safety}))

	// SQLite 写入新规则后模拟外部修改 config.json（触发替换前冲突），并让 SQLite 回滚失败。
	store.err = sensitive.ErrAllowlistStoreClosed
	store.onReplace = func() {
		raw, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		require.NoError(t, os.WriteFile(path, append(raw, '\n'), 0o600))
		store.failNext = 1
	}
	safety = cm.GetContentSafetyConfig()
	safety.Allowlist.Enabled = true
	safety.Allowlist.Entries = []string{"new-entry"}
	err = cm.PatchSettings(config.SettingsPatch{ContentSafety: &safety})
	require.ErrorIs(t, err, config.ErrConfigConflict)
	require.ErrorIs(t, err, sensitive.ErrAllowlistStoreClosed)
	require.True(t, config.IsCommittedError(err))

	// 数据库已留存新规则，但主配置未提交，内存放行开关绝不能变为 true。
	got := cm.GetContentSafetyConfig()
	require.True(t, got.Enabled)
	require.False(t, got.Allowlist.Enabled)
	require.Equal(t, []string{"new-entry"}, got.Allowlist.Entries)
}
