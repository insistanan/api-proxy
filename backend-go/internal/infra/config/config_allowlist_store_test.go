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
	priorID := cm.GetConfig().AllowlistCommitID
	_, err = cm.AddContentSafetyAllowlistEntry("other-entry", config.AllowlistAddOptions{EnableAllowlist: true, ExpectedContentSafetyRevision: confirm.ConfirmationRevision})
	require.NoError(t, err)
	require.NotEqual(t, priorID, cm.GetConfig().AllowlistCommitID)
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
