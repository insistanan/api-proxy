package sensitive

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func TestAllowlistStore_RejectsInvalidRowsWithoutPartialReplacement(t *testing.T) {
	store, err := NewAllowlistStore(filepath.Join(t.TempDir(), "blocked-logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	before := config.AllowlistEntrySnapshot{Entries: []string{"keep"}, Patterns: []string{"keep-*"}}
	require.NoError(t, store.ReplaceAllowlist(before.Entries, before.Patterns))
	for _, tc := range []struct {
		name              string
		entries, patterns []string
	}{
		{"empty-exact", []string{"new", ""}, nil},
		{"empty-wildcard", []string{"new"}, []string{"new-*", ""}},
		{"duplicate-exact", []string{"new", "new"}, nil},
		{"duplicate-wildcard", []string{"new"}, []string{"new-*", "new-*"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Error(t, store.ReplaceAllowlist(tc.entries, tc.patterns))
			got, err := store.LoadAllowlist()
			require.NoError(t, err)
			require.Equal(t, before, got)
		})
	}
}

func TestAllowlistStore_UnknownModeRejectsWholeSnapshot(t *testing.T) {
	db, err := sqlitedb.Open(filepath.Join(t.TempDir(), "blocked-logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	// 模拟已有的其他版本表结构，不放宽生产库的 CHECK 约束。
	_, err = db.ExecContext(t.Context(), `CREATE TABLE safety_allowlist_entries (
		id INTEGER PRIMARY KEY, mode TEXT, value TEXT, position INTEGER, created_at TEXT)`)
	require.NoError(t, err)
	store, err := NewAllowlistStoreWithDB(db)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	_, err = db.ExecContext(t.Context(), `INSERT INTO safety_allowlist_entries (mode, value) VALUES ('exact', 'first'), ('unknown', 'private-value')`)
	require.NoError(t, err)
	got, err := store.LoadAllowlist()
	require.ErrorContains(t, err, "未知匹配模式")
	require.NotContains(t, err.Error(), "private-value")
	require.Zero(t, got)
}

func TestAllowlistStore_DraftAndClearSurviveRestart(t *testing.T) {
	dir := t.TempDir()
	open := func() *config.ConfigManager {
		t.Helper()
		store, err := NewAllowlistStore(filepath.Join(dir, "blocked-logs.db"))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, store.Close()) })
		cm, err := config.NewConfigManager(filepath.Join(dir, "config.json"))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, cm.Close()) })
		cm.SetAllowlistStore(store)
		require.NoError(t, cm.SyncAllowlistEntries())
		return cm
	}
	cm := open()
	settings := cm.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.Allowlist = config.AllowlistConfig{
		Entries:  []string{"first", "", "first", " second "},
		Patterns: []string{"missing-star", "missing-star", "", "test-*"},
	}
	require.NoError(t, cm.UpdateSettings(settings))
	draft := cm.GetContentSafetyConfig()
	require.Equal(t, []string{"first", " second "}, draft.Allowlist.Entries)
	require.Equal(t, []string{"missing-star", "test-*"}, draft.Allowlist.Patterns)
	require.NoError(t, cm.Close())

	cm = open()
	fingerprint := func(settings config.ContentSafetyConfig) string {
		t.Helper()
		revision, err := config.ContentSafetyFingerprint(settings)
		require.NoError(t, err)
		return revision
	}
	require.Equal(t, fingerprint(draft), fingerprint(cm.GetContentSafetyConfig()))
	draft.Allowlist.Enabled = true
	require.ErrorContains(t, cm.PatchSettings(config.SettingsPatch{ContentSafety: &draft}), "通配模式")
	require.False(t, cm.GetContentSafetyConfig().Allowlist.Enabled)
	draft.Allowlist.Patterns = []string{"test-*"}
	draft.Allowlist.Entries = []string{"first", "first"}
	require.ErrorContains(t, cm.PatchSettings(config.SettingsPatch{ContentSafety: &draft}), "重复")
	draft.Allowlist.Entries = nil
	require.NoError(t, cm.PatchSettings(config.SettingsPatch{ContentSafety: &draft}))
	cleared := cm.GetContentSafetyConfig()
	require.Equal(t, []string{}, cleared.Allowlist.Entries)
	require.NoError(t, cm.Close())

	current := open().GetContentSafetyConfig()
	require.Equal(t, cleared.Allowlist, current.Allowlist)
	require.Equal(t, fingerprint(cleared), fingerprint(current))
}

func TestAllowlistStore_MigrationRollbackAndRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	db, err := sqlitedb.Open(filepath.Join(dir, "blocked-logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	logs, err := NewBlockedStoreWithDB(db)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, logs.Close()) })
	allow, err := NewAllowlistStoreWithDB(db)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, allow.Close()) })
	require.NoError(t, allow.ReplaceAllowlist([]string{"db-only", "shared-*"}, []string{"shared-*"}))

	cm, err := config.NewConfigManager(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })
	settings := cm.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.Allowlist.Entries = []string{"shared-*", "*", "file-only"}
	settings.ContentSafety.Allowlist.Patterns = []string{"file-*"}
	require.NoError(t, cm.UpdateSettings(settings))
	cm.SetAllowlistStore(allow)
	require.NoError(t, cm.SyncAllowlistEntries())
	want := config.AllowlistEntrySnapshot{Entries: []string{"db-only", "shared-*", "*", "file-only"}, Patterns: []string{"shared-*", "file-*"}}
	check := func(manager *config.ConfigManager) {
		t.Helper()
		stored, err := allow.LoadAllowlist()
		require.NoError(t, err)
		require.Equal(t, want, stored)
		current := manager.GetContentSafetyConfig().Allowlist
		require.Equal(t, want.Entries, current.Entries)
		require.Equal(t, want.Patterns, current.Patterns)
	}
	check(cm)
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, value := range []string{"db-only", "shared-*", "file-only", "file-*"} {
		require.NotContains(t, string(before), value)
	}

	// 旧行已删除、精确值已插入后让通配组失败，核对 SQLite 事务整体回滚。
	_, err = db.ExecContext(t.Context(), `CREATE TRIGGER fail_wildcard BEFORE INSERT ON safety_allowlist_entries
		WHEN NEW.mode = 'wildcard' BEGIN SELECT RAISE(ABORT, 'reject wildcard'); END`)
	require.NoError(t, err)
	settings = cm.GetSettings()
	settings.ContentSafety.Allowlist.Entries = []string{"new-only"}
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	err = cm.UpdateSettings(settings)
	require.ErrorContains(t, err, "reject wildcard")
	require.False(t, config.IsCommittedError(err))
	check(cm)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
	_, err = db.ExecContext(t.Context(), `DROP TRIGGER fail_wildcard`)
	require.NoError(t, err)

	_, err = logs.Record(t.Context(), BlockedLog{APIType: "messages", BlockType: BlockTypeCredential, RuleName: "named_secret"})
	require.NoError(t, err)
	count, err := logs.Clear(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
	require.NoError(t, cm.Close())
	reopened, err := config.NewConfigManager(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	reopened.SetAllowlistStore(allow)
	require.NoError(t, reopened.SyncAllowlistEntries())
	check(reopened)
	require.NoError(t, allow.Close())
	_, err = allow.LoadAllowlist()
	require.ErrorIs(t, err, ErrAllowlistStoreClosed)
	_, err = logs.List(t.Context(), BlockedLogListOptions{})
	require.NoError(t, err, "关闭借用连接的放行存储不应关闭日志库")
}
