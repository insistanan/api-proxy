package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeAllowlistStore 记录 SQLite 放行存储的最小行为，便于配置包内断言迁移与剥离。
type fakeAllowlistStore struct {
	snapshot     AllowlistEntrySnapshot
	replaces     int
	err          error
	afterReplace func()
	pending      string
	before       AllowlistEntrySnapshot
}

func (f *fakeAllowlistStore) LoadAllowlist() (AllowlistEntrySnapshot, error) {
	if f.err != nil {
		return AllowlistEntrySnapshot{}, f.err
	}
	return AllowlistEntrySnapshot{
		Entries:  append([]string(nil), f.snapshot.Entries...),
		Patterns: append([]string(nil), f.snapshot.Patterns...),
	}, nil
}

func (f *fakeAllowlistStore) ReplaceAllowlist(entries, patterns []string) error {
	if f.err != nil {
		return f.err
	}
	f.replaces++
	f.snapshot = AllowlistEntrySnapshot{
		Entries:  append([]string(nil), entries...),
		Patterns: append([]string(nil), patterns...),
	}
	if f.afterReplace != nil {
		f.afterReplace()
	}
	return nil
}

func (f *fakeAllowlistStore) PrepareAllowlist(id string, before, after AllowlistEntrySnapshot) error {
	if err := f.ReplaceAllowlist(after.Entries, after.Patterns); err != nil {
		return err
	}
	f.pending, f.before = id, before
	return nil
}

func (f *fakeAllowlistStore) ResolveAllowlist(id string) error {
	if f.pending != "" && f.pending != id {
		if err := f.ReplaceAllowlist(f.before.Entries, f.before.Patterns); err != nil {
			return err
		}
	}
	f.pending = ""
	return nil
}

// newAllowlistTestManager 构造已接入 SQLite 放行存储的配置管理器。
// 先清空 config.json 的默认放行条目，模拟迁移完成后的稳定环境，便于断言后续增量写入。
func newAllowlistTestManager(t *testing.T, store AllowlistStore) *ConfigManager {
	t.Helper()
	cm := newTransactionTestManager(t, "messages")
	if store != nil {
		settings := cm.GetSettings()
		settings.ContentSafety.Allowlist.Entries = nil
		settings.ContentSafety.Allowlist.Patterns = nil
		require.NoError(t, cm.UpdateSettings(settings))
		cm.SetAllowlistStore(store)
		require.NoError(t, cm.SyncAllowlistEntries())
	}
	return cm
}

func readConfigFileText(t *testing.T, cm *ConfigManager) string {
	t.Helper()
	data, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	return string(data)
}

// S03：旧 config.json 中的明文放行条目迁移到 SQLite 后，必须从配置文件与导出中消失。
func TestSyncAllowlistEntries_MigratesLegacyEntriesOutOfConfigFile(t *testing.T) {
	store := &fakeAllowlistStore{snapshot: AllowlistEntrySnapshot{Entries: []string{"localhost"}}}
	cm := newAllowlistTestManager(t, nil)

	settings := cm.GetSettings()
	settings.ContentSafety.Allowlist.Entries = []string{"localhost", "old-plaintext-secret"}
	require.NoError(t, cm.UpdateSettings(settings))
	require.Contains(t, readConfigFileText(t, cm), "old-plaintext-secret")

	cm.SetAllowlistStore(store)
	require.NoError(t, cm.SyncAllowlistEntries())

	// 合并去重：SQLite 已有条目与配置旧条目共存，且保留顺序。
	require.Equal(t, []string{"localhost", "old-plaintext-secret"}, store.snapshot.Entries)
	// 磁盘 config.json 与备份不再包含放行原文。
	require.NotContains(t, readConfigFileText(t, cm), "old-plaintext-secret")
	exported, err := cm.ExportConfig()
	require.NoError(t, err)
	require.NotContains(t, string(exported), "old-plaintext-secret")
	// 内存快照仍保留条目，运行期匹配不受影响。
	require.Contains(t, cm.GetSettings().ContentSafety.Allowlist.Entries, "old-plaintext-secret")
}

func TestAllowlistMigration_ConflictRestoresDatabaseSnapshot(t *testing.T) {
	for _, failRollback := range []bool{false, true} {
		name := "restored"
		if failRollback {
			name = "rollback-error"
		}
		t.Run(name, func(t *testing.T) {
			cm := newTransactionTestManager(t, "messages")
			before := cm.GetContentSafetyConfig()
			previous := AllowlistEntrySnapshot{Entries: []string{"db-only"}, Patterns: []string{"db-*"}}
			store := &fakeAllowlistStore{snapshot: previous}
			cm.SetAllowlistStore(store)
			external := readConfigFileText(t, cm) + "\n"
			rollbackErr := errors.New("模拟回滚失败")
			store.afterReplace = func() {
				store.afterReplace = nil
				require.NoError(t, os.WriteFile(cm.configFile, []byte(external), 0o600))
				if failRollback {
					store.err = rollbackErr
				}
			}
			err := cm.SyncAllowlistEntries()
			require.ErrorIs(t, err, ErrConfigConflict)
			require.False(t, IsCommittedError(err))
			require.False(t, cm.allowlistReady)
			require.Equal(t, before, cm.GetContentSafetyConfig())
			require.Equal(t, external, readConfigFileText(t, cm))
			if failRollback {
				require.ErrorIs(t, err, rollbackErr)
				require.ErrorContains(t, err, "回滚 SQLite 放行列表失败")
			} else {
				require.Equal(t, previous, store.snapshot)
			}
		})
	}
}

func TestAllowlistReload_CommittedCleanupErrorKeepsMergedRules(t *testing.T) {
	store := &fakeAllowlistStore{snapshot: AllowlistEntrySnapshot{Entries: []string{"existing"}}}
	cm := newAllowlistTestManager(t, store)
	history := newFakeHistoricalKeyStore()
	cm.SetHistoricalKeyStore(history)
	require.NoError(t, cm.SyncHistoricalKeys())
	require.NoError(t, history.SaveHistoricalKeys("messages", "orphan", []string{"old"}))
	history.failDelete = true
	candidate := readConfigFileForTest(t, cm.configFile)
	candidate.Settings.ContentSafety.Allowlist.Entries = []string{"from-disk"}
	candidate.Settings.ContentSafety.Allowlist.Patterns = []string{"legacy-*"}
	data, err := json.Marshal(candidate)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.configFile, data, 0o600))
	before := store.replaces
	err = cm.reloadFromDisk()
	require.True(t, IsCommittedError(err), "%v", err)
	require.Equal(t, before+1, store.replaces)
	require.Equal(t, []string{"existing", "from-disk"}, store.snapshot.Entries)
	require.Equal(t, []string{"legacy-*"}, store.snapshot.Patterns)
	require.True(t, store.snapshot.matches(cm.GetContentSafetyConfig().Allowlist))
	require.True(t, readConfigFileForTest(t, cm.configFile).HistoricalKeysPending)
	require.NotContains(t, readConfigFileText(t, cm), "from-disk")
	history.failDelete = false
	require.NoError(t, cm.SaveConfig())
	require.Equal(t, before+1, store.replaces)
	require.False(t, readConfigFileForTest(t, cm.configFile).HistoricalKeysPending)
	require.NotContains(t, readConfigFileText(t, cm), "legacy-*")
}

func TestAllowlistBackup_StripsLegacyRulesBeforeStoreIsReady(t *testing.T) {
	cm := &ConfigManager{configFile: filepath.Join(t.TempDir(), "config.json")}
	legacy := `{"Settings":{"contentSafety":{"allowList":{"enabled":true,"Entries":["old-value"],"patterns":["old-*"]}}},"legacyNumber":9007199254740993}`
	require.NoError(t, os.WriteFile(cm.configFile, []byte(legacy), 0o600))
	require.NoError(t, cm.backupConfig())
	files, err := filepath.Glob(filepath.Join(filepath.Dir(cm.configFile), "backups", "config-*.json"))
	require.NoError(t, err)
	require.Len(t, files, 1)
	data, err := os.ReadFile(files[0])
	require.NoError(t, err)
	require.JSONEq(t, `{"Settings":{"contentSafety":{"allowList":{"enabled":true}}},"legacyNumber":9007199254740993}`, string(data))
	require.Contains(t, string(data), "9007199254740993")
	require.Equal(t, legacy, readConfigFileText(t, cm))
}

func TestAllowlistReload_ValidatesDatabaseDraftBeforeEnabling(t *testing.T) {
	store := &fakeAllowlistStore{snapshot: AllowlistEntrySnapshot{Patterns: []string{"*"}}}
	cm := newAllowlistTestManager(t, store)
	before := cm.GetContentSafetyConfig()
	candidate := readConfigFileForTest(t, cm.configFile)
	candidate.Settings.ContentSafety.Enabled = true
	data, err := json.Marshal(candidate)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.configFile, data, 0o600))
	require.ErrorContains(t, cm.reloadFromDisk(), "通配模式")
	require.Equal(t, before, cm.GetContentSafetyConfig())
	require.Zero(t, store.replaces)
}

func TestAllowlistOnlyEdit_ChecksDiskRevisionBeforeSQLite(t *testing.T) {
	store := &fakeAllowlistStore{}
	cm := newAllowlistTestManager(t, store)
	external := readConfigFileText(t, cm) + "\n"
	require.NoError(t, os.WriteFile(cm.configFile, []byte(external), 0o600))
	_, err := cm.AddContentSafetyAllowlistEntry("new-entry")
	require.ErrorIs(t, err, ErrConfigConflict)
	require.Zero(t, store.replaces)
	require.Empty(t, cm.GetContentSafetyConfig().Allowlist.Entries)
	require.Equal(t, external, readConfigFileText(t, cm))
}

// S03：同步完成后的日常写入直写 SQLite，不再改写 config.json 与备份文件。
func TestAddContentSafetyAllowlistEntry_WritesSQLiteOnly(t *testing.T) {
	store := &fakeAllowlistStore{snapshot: AllowlistEntrySnapshot{}}
	cm := newAllowlistTestManager(t, store)
	before := readConfigFileText(t, cm)

	result, err := cm.AddContentSafetyAllowlistEntryWithOptions("sk-from-logs", AllowlistAddOptions{
		Mode:            AllowlistModeExact,
		EnableAllowlist: true,
	})
	require.NoError(t, err)
	require.True(t, result.Added)
	require.False(t, result.AlreadyExists)
	require.Equal(t, AllowlistModeExact, result.Mode)
	require.Equal(t, []string{"sk-from-logs"}, store.snapshot.Entries)
	require.Equal(t, before, readConfigFileText(t, cm), "写入放行条目不应改动 config.json")
	require.NotContains(t, before, "sk-from-logs")

	// 重复添加：不写盘也不重复写 SQLite。
	replaces := store.replaces
	again, err := cm.AddContentSafetyAllowlistEntryWithOptions("sk-from-logs", AllowlistAddOptions{Mode: AllowlistModeExact, EnableAllowlist: true})
	require.NoError(t, err)
	require.False(t, again.Added)
	require.True(t, again.AlreadyExists)
	require.Equal(t, replaces, store.replaces)
}

// S03/S04：返回状态区分重新启用列表（连带旧条目数）、总开关关闭与通配模式。
func TestAddAllowlist_ReportsDistinctStates(t *testing.T) {
	store := &fakeAllowlistStore{snapshot: AllowlistEntrySnapshot{Entries: []string{"already-there"}}}
	cm := newAllowlistTestManager(t, store)
	// 迁移完成后配置条目已清空，旧条目只剩 SQLite 中的 1 条。
	existing := len(cm.GetSettings().ContentSafety.Allowlist.Entries)
	require.Equal(t, 1, existing)

	settings := cm.GetSettings()
	settings.ContentSafety.Enabled = false
	settings.ContentSafety.Allowlist.Enabled = false
	require.NoError(t, cm.UpdateSettings(settings))

	result, err := cm.AddContentSafetyAllowlistEntryWithOptions("new-value", AllowlistAddOptions{
		Mode:            AllowlistModeExact,
		EnableAllowlist: true,
	})
	require.NoError(t, err)
	require.True(t, result.Added)
	require.True(t, result.ReenabledAllowlist)
	require.Equal(t, existing, result.ReenabledEntryCount, "应报告连带启用的旧条目数量")
	require.True(t, result.ContentSafetyDisabled, "总开关关闭时应如实报告当前不生效")
	require.True(t, result.AllowlistEnabled)
	require.Equal(t, existing+1, result.EntryCount)

	// saveOnly：只保存条目，不开启关闭中的列表。
	settings = cm.GetSettings()
	settings.ContentSafety.Allowlist.Enabled = false
	require.NoError(t, cm.UpdateSettings(settings))
	savedOnly, err := cm.AddContentSafetyAllowlistEntryWithOptions("another-value", AllowlistAddOptions{
		Mode:            AllowlistModeExact,
		EnableAllowlist: false,
	})
	require.NoError(t, err)
	require.True(t, savedOnly.Added)
	require.False(t, savedOnly.ReenabledAllowlist)
	require.False(t, savedOnly.AllowlistEnabled)
	require.False(t, cm.GetSettings().ContentSafety.Allowlist.Enabled)
}

// S04：通配模式与精确值分开校验；错误信息按位置定位且不回显重复值。
func TestValidateAllowlist_UnifiedItemAndListValidation(t *testing.T) {
	require.Error(t, ValidateAllowlistItem("", AllowlistModeExact))
	require.Error(t, ValidateAllowlistItem("   ", AllowlistModeExact))
	require.Error(t, ValidateAllowlistItem("*", AllowlistModeWildcard), "通配模式不能仅填星号")
	require.Error(t, ValidateAllowlistItem("**", AllowlistModeWildcard))
	require.Error(t, ValidateAllowlistItem(strings.Repeat("a", 257), AllowlistModeExact))
	require.Error(t, ValidateAllowlistItem("sk-demo-1", AllowlistModeWildcard), "通配模式必须含 '*'")
	require.NoError(t, ValidateAllowlistItem("sk-demo-*", AllowlistModeExact), "精确值允许包含 '*'")
	require.NoError(t, ValidateAllowlistItem("sk-demo-*", AllowlistModeWildcard))
	// 历史遗留的纯星号条目按精确字面量加载，不会扩大放行范围。
	require.NoError(t, ValidateAllowlistItem("*", AllowlistModeExact))

	settings := DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.Allowlist.Enabled = true
	settings.Allowlist.Entries = []string{"a", "a"}
	err := ValidateContentSafetyConfig(settings)
	require.Error(t, err)
	require.Contains(t, err.Error(), "第 2 条", "错误应按条目位置定位")
	require.NotContains(t, err.Error(), `"a"`, "报错不得回显条目原文")

	settings.Allowlist.Entries = []string{"a"}
	settings.Allowlist.Patterns = []string{"no-star"}
	err = ValidateContentSafetyConfig(settings)
	require.Error(t, err)
	require.Contains(t, err.Error(), "通配模式")

	// 关闭时允许保留草稿，不做整表校验。
	settings.Enabled = false
	settings.Allowlist.Patterns = []string{"no-star"}
	require.NoError(t, ValidateContentSafetyConfig(settings))
}

// S03：SQLite 写入失败时保留未提交语义，不发布半更新快照。
func TestAllowlistSQLiteFailureKeepsUncommittedState(t *testing.T) {
	store := &fakeAllowlistStore{snapshot: AllowlistEntrySnapshot{}}
	cm := newAllowlistTestManager(t, store)
	before := cm.GetSettings().ContentSafety.Allowlist.Entries
	store.err = os.ErrPermission
	_, err := cm.AddContentSafetyAllowlistEntryWithOptions("blocked-by-sqlite", AllowlistAddOptions{Mode: AllowlistModeExact, EnableAllowlist: true})
	require.Error(t, err)
	require.Equal(t, before, cm.GetSettings().ContentSafety.Allowlist.Entries, "失败时不得发布内存快照")
	require.NotContains(t, readConfigFileText(t, cm), "blocked-by-sqlite")
}

// S08 联动：通过日志页新增放行条目后，内容安全指纹变化以拒绝旧草稿覆盖。
func TestContentSafetyFingerprint_ChangesOnAllowlistAdd(t *testing.T) {
	store := &fakeAllowlistStore{snapshot: AllowlistEntrySnapshot{}}
	cm := newAllowlistTestManager(t, store)
	rev, err := ContentSafetyFingerprint(cm.GetSettings().ContentSafety)
	require.NoError(t, err)

	_, err = cm.AddContentSafetyAllowlistEntryWithOptions("sk-new", AllowlistAddOptions{
		Mode:            AllowlistModeExact,
		EnableAllowlist: true,
	})
	require.NoError(t, err)
	updated, err := ContentSafetyFingerprint(cm.GetSettings().ContentSafety)
	require.NoError(t, err)
	require.NotEqual(t, rev, updated)
}

func TestAllowlistPatterns_RoundTripThroughJSON(t *testing.T) {
	settings := DefaultContentSafetyConfig()
	settings.Allowlist.Patterns = []string{"sk-demo-*"}
	data, err := json.Marshal(settings)
	require.NoError(t, err)
	require.Contains(t, string(data), `"patterns":["sk-demo-*"]`)

	var restored ContentSafetyConfig
	require.NoError(t, json.Unmarshal(data, &restored))
	require.Equal(t, []string{"sk-demo-*"}, restored.Allowlist.Patterns)
}
