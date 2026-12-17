package config

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/atomicfile"
)

const maxBackups = 10

// ExportConfig 生成可替换配置文件的快照，不触发落盘、归一化或历史 Key 同步。
// 放行条目由 SQLite 独立存储时，不随导出文件泄露。
func (cm *ConfigManager) ExportConfig() ([]byte, error) {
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
	return json.MarshalIndent(snapshot, "", "  ")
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
		for _, set := range config.channelSets() {
			ensureUpstreamIDs(*set.upstreams)
		}
		config.SchemaVersion = currentConfigSchema
	}
	if err := materializeFreeChannels(&config); err != nil {
		return err
	}
	// 保存前把旧版布尔开关迁移为按协议的单一身份配置，保证落盘内容与运行时一致。
	normalizeClientDisguiseIn(&config)
	if err := validateConfig(&config); err != nil {
		return err
	}
	// 清理已废弃字段，确保不会被序列化到 JSON
	config.CurrentUpstream = 0
	config.CurrentResponsesUpstream = 0

	// 历史 Key 先随配置提交完整待同步快照，再更新指标库。
	// 前次同步失败时，候选仍包含完整历史 Key，可与本次修改一起恢复。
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
		// 启用中的规则已通过整表校验。关闭时按存储顺序去空、去重，保留待修正的规则内容。
		if !config.Settings.ContentSafety.Enabled || !allow.Enabled {
			allow.Entries = mergeAllowlistUnique(nil, allow.Entries)
			allow.Patterns = mergeAllowlistUnique(nil, allow.Patterns)
		} else if allow.Entries == nil {
			allow.Entries = []string{}
		}
	}
	allowlistChanged := stripAllowlist && !previous.matches(*allow)
	if err := cm.checkDiskRevisionLocked(expectedDigest); err != nil {
		return err
	}
	if err := cm.resolveAllowlistLocked(); err != nil {
		return err
	}
	// 仅修改放行条目时，SQLite 事务就是提交点。迁移必须回写磁盘，即使条目没有变化。
	if allowlistChanged && stored == nil && !config.HistoricalKeysPending {
		onlyEntries, err := onlyAllowlistChanged(cm.config, config)
		if err != nil {
			return err
		}
		if onlyEntries {
			if err := cm.replaceAllowlistLocked(*allow); err != nil {
				return err
			}
			cm.publishConfigLocked(config)
			return nil
		}
	}
	if allowlistChanged {
		config.AllowlistCommitID = rand.Text()
	}
	persisted := cloneConfig(config)
	clearRuntimePromotions(&persisted)
	if stripHistoricalKeys && !config.HistoricalKeysPending {
		clearHistoricalKeys(&persisted)
	}
	if stripAllowlist {
		clearAllowlistEntriesForDisk(&persisted)
	}

	data, err := json.MarshalIndent(persisted, "", "  ")
	if err != nil {
		return err
	}
	if err := cm.backupConfig(); err != nil {
		return fmt.Errorf("备份当前配置失败: %w", err)
	}
	if allowlistChanged {
		next := AllowlistEntrySnapshot{Entries: allow.Entries, Patterns: allow.Patterns}
		if err := cm.allowlistStore.PrepareAllowlist(config.AllowlistCommitID, previous, next); err != nil {
			return fmt.Errorf("准备 SQLite 放行列表失败: %w", err)
		}
		cm.allowlistRecoveryPending = true
	}
	// 混合写入以配置文件替换为提交点。SQLite 写入期间也可能发生外部编辑。
	err = cm.checkDiskRevisionLocked(expectedDigest)
	if err == nil {
		err = atomicfile.Write(cm.configFile, data, atomicfile.Options{TempPrefix: ".config-", Mode: 0o600})
	}
	if err != nil && !atomicfile.IsCommitted(err) {
		if rollbackErr := cm.resolveAllowlistLocked(); rollbackErr != nil {
			return errors.Join(err, fmt.Errorf("回滚 SQLite 放行列表失败: %w", rollbackErr))
		}
		return err
	}
	cm.publishConfigLocked(config)
	cm.persistedDigest = configDigest(data)
	if resolveErr := cm.resolveAllowlistLocked(); resolveErr != nil {
		return errors.Join(err, &atomicfile.CommittedError{Phase: "allowlist", Err: resolveErr})
	}
	if stripHistoricalKeys && config.HistoricalKeysPending {
		if syncErr := cm.finishHistoricalKeysLocked(); syncErr != nil {
			return errors.Join(err, &atomicfile.CommittedError{Phase: "historical_keys", Err: syncErr})
		}
	}
	return err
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
	if _, err := os.Stat(cm.configFile); os.IsNotExist(err) {
		return nil
	}

	backupDir := filepath.Join(filepath.Dir(cm.configFile), "backups")
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return fmt.Errorf("创建备份目录失败: %w", err)
	}

	// 读取当前配置
	data, err := os.ReadFile(cm.configFile)
	if err != nil {
		return fmt.Errorf("读取配置文件失败: %w", err)
	}

	data, _, err = stripBackupAllowlist(data, "settings", "contentSafety", "allowlist")
	if err != nil {
		return fmt.Errorf("剥离备份中的放行条目失败: %w", err)
	}

	// 创建备份文件
	timestamp := time.Now().Format("2006-01-02T15-04-05.000000000")
	backup, err := os.CreateTemp(backupDir, "config-"+timestamp+"-*.json")
	if err != nil {
		return fmt.Errorf("创建配置备份失败: %w", err)
	}
	_, writeErr := backup.Write(data)
	if err := errors.Join(writeErr, backup.Close()); err != nil {
		return fmt.Errorf("写入备份文件失败: %w", err)
	}

	// 清理旧备份
	return cm.cleanupOldBackups(backupDir)
}

// cleanupOldBackups 清理旧备份
func (cm *ConfigManager) cleanupOldBackups(backupDir string) error {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return fmt.Errorf("读取配置备份目录失败: %w", err)
	}

	backups := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), "config-") && strings.HasSuffix(entry.Name(), ".json") {
			backups = append(backups, entry.Name())
		}
	}

	// 删除最旧的备份
	for _, name := range backups[:max(0, len(backups)-maxBackups)] {
		if err := os.Remove(filepath.Join(backupDir, name)); err != nil {
			return fmt.Errorf("清理旧配置备份失败: %w", err)
		}
	}
	return nil
}
