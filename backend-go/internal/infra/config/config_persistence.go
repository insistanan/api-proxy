package config

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"insistanan/api-proxy/internal/storage/atomicfile"
)

const maxBackups = 10

// prepareExportSnapshot 生成用于导出的干净配置副本（不含运行期提升、退役字段及 SQLite 放行条目）。
func (cm *ConfigManager) prepareExportSnapshot() Config {
	snapshot := cm.GetConfig()
	snapshot.AllowlistCommitID = ""
	snapshot.CurrentUpstream, snapshot.CurrentResponsesUpstream = 0, 0
	clearRuntimePromotions(&snapshot)
	cm.mu.RLock()
	stripAllowlist := cm.allowlistReady && cm.allowlistStore != nil
	cm.mu.RUnlock()
	if stripAllowlist {
		clearAllowlistEntriesForDisk(&snapshot)
	}
	for _, set := range snapshot.channelSets() {
		for index := range *set.upstreams {
			(*set.upstreams)[index].retiredOptions = ""
		}
	}
	return snapshot
}

// ExportConfig 生成可替换配置文件的统一 JSON 快照，不触发落盘、归一化或历史 Key 同步。
// 放行条目由 SQLite 独立存储时，不随导出文件泄露。
func (cm *ConfigManager) ExportConfig() ([]byte, error) {
	return json.MarshalIndent(cm.prepareExportSnapshot(), "", "  ")
}

// mutateConfig 在候选快照上应用更改；提交后的收尾仍在写锁内执行。
func (cm *ConfigManager) mutateConfig(edit func(*Config) error, afterCommit ...func()) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	candidate := cloneConfig(cm.config)
	if err := edit(&candidate); err != nil {
		return err
	}
	err := cm.saveConfigLocked(candidate)
	if err == nil || IsCommittedError(err) {
		for _, finish := range afterCommit {
			finish()
		}
	}
	return err
}

// saveConfigLocked 提交配置变更（R3 唯一提交入口，调用方必须已持锁）。
// 顺序：序列化候选 → 备份旧文件 → 原子替换（提交点）→ 发布新快照。
//   - 提交点前失败：原文件保持原样，当前快照不变，返回普通错误（未提交）；
//   - 提交点后失败（目录同步等）：文件已是新内容，快照同样发布，
//     返回 *atomicfile.CommittedError（调用方不得按未提交重试）。
func (cm *ConfigManager) saveConfigLocked(config Config) error {
	return cm.saveConfigRevisionLocked(config, cm.persistedDigest, nil)
}

// 加载时传入合并前的数据库快照，强制回写待迁移文件。日常编辑以已发布配置为基线。
func (cm *ConfigManager) saveConfigRevisionLocked(config Config, expectedDigest string, stored *AllowlistEntrySnapshot) error {
	return cm.saveConfigRevisionWithOptionsLocked(config, expectedDigest, cm.splitPersistedDigest, stored, false)
}

type preparedSave struct {
	candidate           Config
	stripHistoricalKeys bool
	stripAllowlist      bool
	allowlistChanged    bool
	previousAllowlist   AllowlistEntrySnapshot
}

type configWriteItem struct {
	splitName string // 空串表示主 config.json
	path      string
	prefix    string
	data      []byte
	digest    string
}

func (cm *ConfigManager) saveConfigRevisionWithOptionsLocked(
	config Config,
	expectedDigest string,
	expectedSplitDigests map[string]string,
	stored *AllowlistEntrySnapshot,
	forceWriteAll bool,
) error {
	cm.ensureSplitDigestsMapLocked()
	prepared, err := cm.prepareSaveCandidateLocked(config, stored)
	if err != nil {
		return err
	}
	if err := cm.checkAllRevisionsLocked(expectedDigest, expectedSplitDigests); err != nil {
		return err
	}
	if err := cm.resolveAllowlistLocked(); err != nil {
		return err
	}

	// 仅修改放行条目时，SQLite 事务就是提交点。迁移或导入必须回写磁盘，即使条目没有变化。
	allow := prepared.candidate.Settings.ContentSafety.Allowlist
	if prepared.allowlistChanged && stored == nil && !prepared.candidate.HistoricalKeysPending && !forceWriteAll {
		onlyEntries, err := onlyAllowlistChanged(cm.config, prepared.candidate)
		if err != nil {
			return err
		}
		if onlyEntries {
			if err := cm.replaceAllowlistLocked(allow); err != nil {
				return err
			}
			cm.publishConfigLocked(prepared.candidate)
			return nil
		}
	}
	if prepared.allowlistChanged {
		prepared.candidate.AllowlistCommitID = rand.Text()
	}

	items, err := cm.planConfigWritesLocked(prepared, expectedDigest, expectedSplitDigests, stored != nil, forceWriteAll)
	if err != nil {
		return err
	}
	if err := cm.backupPlannedWrites(items); err != nil {
		return err
	}
	if prepared.allowlistChanged {
		next := AllowlistEntrySnapshot{Entries: allow.Entries, Patterns: allow.Patterns}
		if err := cm.allowlistStore.PrepareAllowlist(prepared.candidate.AllowlistCommitID, prepared.previousAllowlist, next); err != nil {
			return fmt.Errorf("准备 SQLite 放行列表失败: %w", err)
		}
		cm.allowlistRecoveryPending = true
	}

	// 写入前再次核对外部编辑，避免 SQLite / 备份期间被外部改写。
	if err := cm.checkAllRevisionsLocked(expectedDigest, expectedSplitDigests); err != nil {
		return cm.rollbackAllowlistOnFailureLocked(err)
	}
	return cm.commitPlannedWritesLocked(items, prepared, expectedDigest, expectedSplitDigests)
}

func (cm *ConfigManager) prepareSaveCandidateLocked(config Config, stored *AllowlistEntrySnapshot) (preparedSave, error) {
	// SaveConfig 也可能传入当前快照；所有归一化仅作用于独立候选。
	config = cloneConfig(config)
	if config.SchemaVersion == 0 {
		// 兼容由旧版结构体创建的候选；磁盘配置的缺省值在加载入口处理。
		if config.Settings.Schedules.Fingerprint.Protocols == nil && config.Settings.Schedules.Fingerprint.IntervalMinutes == 0 {
			config.Settings.Schedules = DefaultScheduleSettings()
		}
		if config.Insights == (InsightsSettings{}) {
			config.Insights = DefaultInsightsSettings()
		}
		if isZeroOfficialSkillsSettings(config.OfficialSkills) {
			config.OfficialSkills = DefaultOfficialSkillsSettings()
		}
		for _, set := range config.channelSets() {
			ensureUpstreamIDs(*set.upstreams)
		}
		config.SchemaVersion = currentConfigSchema
	}
	if err := materializeFreeChannels(&config); err != nil {
		return preparedSave{}, err
	}
	// 保存前把旧版布尔开关迁移为按协议的单一身份配置，保证落盘内容与运行时一致。
	normalizeClientDisguiseIn(&config)
	if err := validateConfig(&config); err != nil {
		return preparedSave{}, err
	}
	config.CurrentUpstream = 0
	config.CurrentResponsesUpstream = 0

	// 历史 Key 先随配置提交完整待同步快照，再更新指标库。
	stripHistoricalKeys := cm.historicalKeysReady && cm.historicalKeyStore != nil
	if stripHistoricalKeys && (config.HistoricalKeysPending || historicalKeysChanged(cm.config, config)) {
		config.HistoricalKeysPending = true
	}
	stripAllowlist := cm.allowlistReady && cm.allowlistStore != nil
	current := cm.config.Settings.ContentSafety.Allowlist
	previous := AllowlistEntrySnapshot{Entries: current.Entries, Patterns: current.Patterns}
	if stored != nil {
		previous = *stored
	}
	allow := &config.Settings.ContentSafety.Allowlist
	if stripAllowlist {
		if !config.Settings.ContentSafety.Enabled || !allow.Enabled {
			allow.Entries = mergeAllowlistUnique(nil, allow.Entries)
			allow.Patterns = mergeAllowlistUnique(nil, allow.Patterns)
		} else if allow.Entries == nil {
			allow.Entries = []string{}
		}
	}
	return preparedSave{
		candidate:           config,
		stripHistoricalKeys: stripHistoricalKeys,
		stripAllowlist:      stripAllowlist,
		allowlistChanged:    stripAllowlist && !previous.matches(*allow),
		previousAllowlist:   previous,
	}, nil
}

func (cm *ConfigManager) planConfigWritesLocked(
	prepared preparedSave,
	expectedDigest string,
	expectedSplitDigests map[string]string,
	hasStoredAllowlist bool,
	forceWriteAll bool,
) ([]configWriteItem, error) {
	persisted := cloneConfig(prepared.candidate)
	clearRuntimePromotions(&persisted)
	if prepared.stripHistoricalKeys && !prepared.candidate.HistoricalKeysPending {
		clearHistoricalKeys(&persisted)
	}
	if prepared.stripAllowlist {
		clearAllowlistEntriesForDisk(&persisted)
	}

	coreData, err := marshalCoreConfig(persisted)
	if err != nil {
		return nil, err
	}
	splitData, err := marshalAllSplitFiles(persisted)
	if err != nil {
		return nil, err
	}
	coreDigest := configDigest(coreData)

	dirtySplits := make([]configWriteItem, 0, len(splitFileNames))
	missingSplits := false
	for _, name := range splitFileNames {
		data := splitData[name]
		digest := configDigest(data)
		expDigest := expectedSplitDigests[name]
		if expDigest == "" {
			missingSplits = true
		}
		if forceWriteAll || expDigest == "" || digest != expDigest {
			dirtySplits = append(dirtySplits, configWriteItem{
				splitName: name,
				path:      cm.splitFilePath(name),
				prefix:    "." + strings.TrimSuffix(name, ".json") + "-",
				data:      data,
				digest:    digest,
			})
		}
	}

	mainDirty := forceWriteAll || expectedDigest == "" || coreDigest != expectedDigest ||
		prepared.allowlistChanged || prepared.candidate.HistoricalKeysPending || hasStoredAllowlist
	if !mainDirty && len(dirtySplits) == 0 {
		mainDirty = true
	}

	mainItem := configWriteItem{
		path:   cm.configFile,
		prefix: ".config-",
		data:   coreData,
		digest: coreDigest,
	}
	items := make([]configWriteItem, 0, len(dirtySplits)+1)
	// 旧单文件迁移到拆分目录时（补齐缺失的 settings/*.json 且无放行混合事务），
	// 先落盘拆分文件再改写主 config.json，避免中途中断丢失尚未拆出的域配置。
	if !prepared.allowlistChanged && mainDirty && missingSplits && len(dirtySplits) > 0 && expectedDigest != "" && !forceWriteAll {
		items = append(items, dirtySplits...)
		items = append(items, mainItem)
		return items, nil
	}
	if mainDirty {
		items = append(items, mainItem)
	}
	items = append(items, dirtySplits...)
	return items, nil
}

func (cm *ConfigManager) backupPlannedWrites(items []configWriteItem) error {
	needSettingsDir := false
	for _, item := range items {
		if item.splitName == "" {
			if err := cm.backupConfig(); err != nil {
				return fmt.Errorf("备份当前配置失败: %w", err)
			}
			continue
		}
		needSettingsDir = true
		if err := cm.backupSplitFile(item.splitName); err != nil {
			return fmt.Errorf("备份当前配置失败: %w", err)
		}
	}
	if needSettingsDir {
		if err := os.MkdirAll(cm.settingsDir(), 0o755); err != nil {
			return fmt.Errorf("创建拆分配置目录失败: %w", err)
		}
	}
	return nil
}

func (cm *ConfigManager) commitPlannedWritesLocked(
	items []configWriteItem,
	prepared preparedSave,
	expectedDigest string,
	expectedSplitDigests map[string]string,
) error {
	planned := make(map[string]bool, len(items))
	for _, item := range items {
		planned[item.splitName] = true
	}
	written := make(map[string]bool, len(items))
	committed := false
	wroteSplit := false
	var commitErr error

	for _, item := range items {
		wErr := atomicfile.Write(item.path, item.data, atomicfile.Options{
			TempPrefix: item.prefix,
			Mode:       0o600,
		})
		if wErr != nil && !atomicfile.IsCommitted(wErr) {
			if !committed {
				return cm.rollbackAllowlistOnFailureLocked(wErr)
			}
			commitErr = errors.Join(commitErr, &atomicfile.CommittedError{Phase: "split_settings", Err: wErr})
			break
		}
		committed = true
		written[item.splitName] = true
		if item.splitName == "" {
			cm.persistedDigest = item.digest
		} else {
			cm.splitPersistedDigest[item.splitName] = item.digest
			wroteSplit = true
		}
		if wErr != nil {
			commitErr = errors.Join(commitErr, wErr)
		}
	}

	// 对未在本次重写但已通过磁盘版本校验的文件，同步其基线摘要，避免启动/重载回写后丢失未改域的摘要。
	if !planned[""] && expectedDigest != "" {
		cm.persistedDigest = expectedDigest
	}
	for _, name := range splitFileNames {
		if !planned[name] && expectedSplitDigests[name] != "" {
			cm.splitPersistedDigest[name] = expectedSplitDigests[name]
		}
	}

	// 只发布实际已提交的域，确保内存快照与磁盘文件及持久化摘要保持一致。
	cm.publishConfigLocked(buildCommittedSnapshot(cm.config, prepared.candidate, items, written))
	if wroteSplit {
		cm.ensureSettingsDirWatched()
	}
	if resolveErr := cm.resolveAllowlistLocked(); resolveErr != nil {
		return errors.Join(commitErr, &atomicfile.CommittedError{Phase: "allowlist", Err: resolveErr})
	}
	if prepared.stripHistoricalKeys && prepared.candidate.HistoricalKeysPending && written[""] {
		if syncErr := cm.finishHistoricalKeysLocked(); syncErr != nil {
			return errors.Join(commitErr, &atomicfile.CommittedError{Phase: "historical_keys", Err: syncErr})
		}
	}
	return commitErr
}

func buildCommittedSnapshot(prev, candidate Config, items []configWriteItem, written map[string]bool) Config {
	mainPlanned := false
	for _, item := range items {
		if item.splitName == "" {
			mainPlanned = true
			break
		}
	}
	if mainPlanned && !written[""] {
		published := cloneConfig(prev)
		for _, item := range items {
			if item.splitName != "" && written[item.splitName] {
				copySplitField(&published, candidate, item.splitName)
			}
		}
		return published
	}
	published := cloneConfig(candidate)
	for _, item := range items {
		if item.splitName != "" && !written[item.splitName] {
			copySplitField(&published, prev, item.splitName)
		}
	}
	return published
}

func (cm *ConfigManager) checkAllRevisionsLocked(expectedDigest string, expectedSplitDigests map[string]string) error {
	if err := cm.checkDiskRevisionLocked(expectedDigest); err != nil {
		return err
	}
	return cm.checkSplitRevisionsLocked(expectedSplitDigests, splitFileNames)
}

func (cm *ConfigManager) rollbackAllowlistOnFailureLocked(cause error) error {
	if rollbackErr := cm.resolveAllowlistLocked(); rollbackErr != nil {
		return errors.Join(cause, fmt.Errorf("回滚 SQLite 放行列表失败: %w", rollbackErr))
	}
	return cause
}

// 外部编辑不受进程锁约束，发现磁盘已变化时拒绝用旧快照覆盖。
// 检查与替换之间仍依赖外部写入者协作，不能视作文件系统级 CAS。
func (cm *ConfigManager) checkDiskRevisionLocked(expectedDigest string) error {
	data, err := os.ReadFile(cm.configFile)
	if errors.Is(err, os.ErrNotExist) {
		if expectedDigest == "" {
			return nil
		}
		return fmt.Errorf("配置文件已被移走或删除: %w", ErrConfigConflict)
	}
	if err != nil {
		return fmt.Errorf("核对配置文件版本失败: %w", err)
	}
	if configDigest(data) != expectedDigest {
		return fmt.Errorf("磁盘配置已变化，请等待重载并刷新后重试: %w", ErrConfigConflict)
	}
	return nil
}

// SaveConfig 保存配置
func (cm *ConfigManager) SaveConfig() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	return cm.saveConfigLocked(cm.config)
}

// backupConfig 备份配置。失败显式返回（提交前失败语义），
// 不再静默吞掉——备份失败时中止本次写入。
func (cm *ConfigManager) backupConfig() error {
	data, err := os.ReadFile(cm.configFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}
	data, _, err = stripBackupAllowlist(data, "settings", "contentSafety", "allowlist")
	if err != nil {
		return fmt.Errorf("剥离备份中的放行条目失败: %w", err)
	}
	backupDir := filepath.Join(filepath.Dir(cm.configFile), "backups")
	return writeBackupFile(backupDir, "config-", data)
}

// cleanupOldBackups 清理主配置旧备份。
func (cm *ConfigManager) cleanupOldBackups(backupDir string) error {
	return cleanupOldBackupsWithPrefix(backupDir, "config-")
}
