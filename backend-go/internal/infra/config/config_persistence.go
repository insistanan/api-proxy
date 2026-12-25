package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"

	"insistanan/api-proxy/internal/storage/atomicfile"
)

const maxBackups = 10

// 序列化视图与快照共享只读字段。只有需要剔除次数促销或历史 Key 的渠道列表才复制一次。
func stripRuntimeChannelFields(cfg *Config, stripHistory bool) bool {
	changed := false
	for _, set := range cfg.channelSets() {
		list := *set.upstreams
		copied := false
		for i := range list {
			if list[i].PromotionCount <= 0 && (!stripHistory || len(list[i].HistoricalAPIKeys) == 0) {
				continue
			}
			if !copied {
				list = slices.Clone(list)
				*set.upstreams = list
				copied, changed = true, true
			}
			// 次数与时间混合限制整体结束，避免重启后变成仅按时间促销。
			if list[i].PromotionCount > 0 {
				list[i].PromotionCount = 0
				list[i].PromotionUntil = nil
			}
			if stripHistory {
				list[i].HistoricalAPIKeys = nil
			}
		}
	}
	return changed
}

// prepareExportSnapshot 只用于序列化，保留历史 Key，不导出 SQLite 放行条目。
func (cm *ConfigManager) prepareExportSnapshot() Config {
	cm.mu.RLock()
	snapshot := cm.readSnapshot().config
	stripAllowlist := cm.allowlistReady && cm.allowlistStore != nil
	cm.mu.RUnlock()
	stripRuntimeChannelFields(&snapshot, false)
	if stripAllowlist {
		clearAllowlistEntriesForDisk(&snapshot)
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

// saveConfigLocked 接管独立候选，调用方必须持有写锁，提交后不得再修改候选。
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
	deferAllowlistWrite bool
	previousAllowlist   AllowlistEntrySnapshot
}

type configWriteItem struct {
	splitName      string // 空串表示主 config.json
	path           string
	prefix         string
	data           []byte
	digest         string
	expectedDigest string
}

// 放行条目与配置文件同时变化时先写 SQLite，再以主配置文件原子替换为提交点。
// 主文件替换前失败会尽力把 SQLite 恢复为旧规则；恢复失败则保留新规则并报告已提交。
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

	// 仅修改放行条目时，SQLite 事务就是提交点。迁移或导入必须回写磁盘，即使条目没有变化。
	allow := prepared.candidate.Settings.ContentSafety.Allowlist
	if prepared.allowlistChanged && !cm.allowlistConfigDrift && stored == nil && !prepared.candidate.HistoricalKeysPending && !forceWriteAll {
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

	items, err := cm.planConfigWritesLocked(prepared, expectedDigest, expectedSplitDigests, stored != nil, forceWriteAll)
	if err != nil {
		return err
	}
	if err := cm.backupPlannedWrites(items); err != nil {
		return err
	}
	if prepared.allowlistChanged {
		if allowlistNeedsDisableBeforeWrite(cm.config.Settings.ContentSafety, prepared.candidate.Settings.ContentSafety) {
			prepared.deferAllowlistWrite = true
		} else if err := cm.replaceAllowlistLocked(allow); err != nil {
			return err
		}
	}
	return cm.commitPlannedWritesLocked(items, prepared, expectedDigest, expectedSplitDigests)
}

func (cm *ConfigManager) prepareSaveCandidateLocked(config Config, stored *AllowlistEntrySnapshot) (preparedSave, error) {
	// 调用方交出独立候选，归一化和发布沿用这份配置，不再复制所有嵌套字段。
	if _, err := materializeFreeChannels(&config); err != nil {
		return preparedSave{}, err
	}
	if _, err := normalizeAndValidateConfig(&config); err != nil {
		return preparedSave{}, err
	}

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
			allow.Entries = mergeUniqueNonEmpty(nil, allow.Entries)
			allow.Patterns = mergeUniqueNonEmpty(nil, allow.Patterns)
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
	persisted := prepared.candidate
	stripRuntimeChannelFields(&persisted, prepared.stripHistoricalKeys && !persisted.HistoricalKeysPending)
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
				splitName:      name,
				path:           cm.splitFilePath(name),
				prefix:         "." + strings.TrimSuffix(name, ".json") + "-",
				data:           data,
				digest:         digest,
				expectedDigest: expDigest,
			})
		}
	}

	mainDirty := forceWriteAll || expectedDigest == "" || coreDigest != expectedDigest ||
		prepared.allowlistChanged || prepared.candidate.HistoricalKeysPending || hasStoredAllowlist
	// 运行时次数促销也需要发布，但文件内容未变时不备份、不替换。

	mainItem := configWriteItem{
		path:           cm.configFile,
		prefix:         ".config-",
		data:           coreData,
		digest:         coreDigest,
		expectedDigest: expectedDigest,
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
	// 存在表示计划写入，值表示文件已替换；空文件名代表主配置。
	written := make(map[string]bool, len(items))
	for _, item := range items {
		written[item.splitName] = false
	}
	committed := false
	wroteSplit := false
	var commitErr error
	if len(items) > 1 {
		if err := cm.checkAllRevisionsLocked(expectedDigest, expectedSplitDigests); err != nil {
			return cm.failPlannedWritesBeforeCommitLocked(prepared, err)
		}
	}

	for _, item := range items {
		expected := item.expectedDigest
		checkRevision := func() error { return cm.checkDiskRevisionLocked(expected) }
		if item.splitName != "" {
			name := item.splitName
			checkRevision = func() error { return cm.checkSplitRevisionLocked(name, expected) }
		}
		wErr := atomicfile.Write(item.path, item.data, atomicfile.Options{
			TempPrefix:    item.prefix,
			Mode:          0o600,
			BeforeReplace: checkRevision,
		})
		if wErr != nil && !atomicfile.IsCommitted(wErr) {
			if !committed {
				return cm.failPlannedWritesBeforeCommitLocked(prepared, wErr)
			}
			commitErr = errors.Join(commitErr, &atomicfile.CommittedError{Phase: "split_settings", Err: wErr})
			break
		}
		committed = true
		written[item.splitName] = true
		if item.splitName == "" {
			cm.persistedDigest = item.digest
			cm.allowlistConfigDrift = false
		} else {
			cm.splitPersistedDigest[item.splitName] = item.digest
			wroteSplit = true
		}
		if wErr != nil {
			commitErr = errors.Join(commitErr, wErr)
		}
	}

	// 对未在本次重写但已通过磁盘版本校验的文件，同步其基线摘要，避免启动/重载回写后丢失未改域的摘要。
	if _, planned := written[""]; !planned && expectedDigest != "" {
		cm.persistedDigest = expectedDigest
	}
	for _, name := range splitFileNames {
		if _, planned := written[name]; !planned && expectedSplitDigests[name] != "" {
			cm.splitPersistedDigest[name] = expectedSplitDigests[name]
		}
	}

	if prepared.deferAllowlistWrite && written[""] {
		if allowErr := cm.replaceAllowlistLocked(prepared.candidate.Settings.ContentSafety.Allowlist); allowErr != nil {
			prepared.candidate.Settings.ContentSafety.Allowlist.Entries = slices.Clone(prepared.previousAllowlist.Entries)
			prepared.candidate.Settings.ContentSafety.Allowlist.Patterns = slices.Clone(prepared.previousAllowlist.Patterns)
			commitErr = errors.Join(commitErr, &atomicfile.CommittedError{Phase: "allowlist", Err: allowErr})
		}
	}

	// 只发布实际已提交的域，确保内存快照与磁盘文件及持久化摘要保持一致。
	cm.publishConfigLocked(buildCommittedSnapshot(cm.config, prepared.candidate, written))
	if wroteSplit {
		cm.ensureSettingsDirWatched()
	}
	if prepared.stripHistoricalKeys && prepared.candidate.HistoricalKeysPending && written[""] {
		if syncErr := cm.finishHistoricalKeysLocked(); syncErr != nil {
			return errors.Join(commitErr, &atomicfile.CommittedError{Phase: "historical_keys", Err: syncErr})
		}
	}
	return commitErr
}

func buildCommittedSnapshot(prev, candidate Config, written map[string]bool) Config {
	if committed, planned := written[""]; planned && !committed {
		// 单文件迁移时拆分文件可能先提交。主文件仍是旧版，不能发布候选中的渠道。
		published := cloneConfig(prev)
		for name, saved := range written {
			if saved {
				copySplitField(&published, candidate, name)
			}
		}
		return published
	}
	// 直接发布独立候选，只还原未提交的拆分域。
	for name, saved := range written {
		if !saved {
			copySplitField(&candidate, prev, name)
		}
	}
	return candidate
}

func (cm *ConfigManager) checkAllRevisionsLocked(expectedDigest string, expectedSplitDigests map[string]string) error {
	if err := cm.checkDiskRevisionLocked(expectedDigest); err != nil {
		return err
	}
	return cm.checkSplitRevisionsLocked(expectedSplitDigests)
}

// 当前配置启用着放行校验、且候选关闭开关并写入未通过启用态校验的草稿时，
// 先提交主配置文件关闭开关再写 SQLite，防止两次写入间进程退出导致重启校验失败。
func allowlistNeedsDisableBeforeWrite(current, candidate ContentSafetyConfig) bool {
	if !current.Enabled || (candidate.Enabled && candidate.Allowlist.Enabled) {
		return false
	}
	check := candidate.Allowlist
	check.Enabled = true
	return validateAllowlistConfig(check) != nil
}

// 混合写入在配置替换前失败时恢复 SQLite 旧规则；恢复失败说明新规则已留在数据库，按已提交报告并发布实际规则。
func (cm *ConfigManager) failPlannedWritesBeforeCommitLocked(prepared preparedSave, cause error) error {
	if !prepared.allowlistChanged || prepared.deferAllowlistWrite {
		return cause
	}
	previous := prepared.previousAllowlist
	if rollbackErr := cm.allowlistStore.ReplaceAllowlist(previous.Entries, previous.Patterns); rollbackErr != nil {
		cm.publishAllowlistAfterRollbackFailureLocked(prepared.candidate.Settings.ContentSafety)
		return errors.Join(cause,
			fmt.Errorf("回滚 SQLite 放行列表失败，请核对数据库中的规则: %w", rollbackErr),
			&atomicfile.CommittedError{Phase: "allowlist", Err: rollbackErr})
	}
	return cause
}

// 数据库留下新规则但配置文件未提交时，同步数据库中的实际规则。
// 不把未落盘的启用开关或关闭内容安全总开关写入内存；仅在候选关闭开关时保守停用内存放行列表，避免旧开关启用新草稿。
func (cm *ConfigManager) publishAllowlistAfterRollbackFailureLocked(candidate ContentSafetyConfig) {
	published := cloneConfig(cm.config)
	enabled := published.Settings.ContentSafety.Allowlist.Enabled
	if !candidate.Enabled || !candidate.Allowlist.Enabled {
		enabled = false
	}
	if enabled != published.Settings.ContentSafety.Allowlist.Enabled {
		cm.allowlistConfigDrift = true
	}
	published.Settings.ContentSafety.Allowlist = AllowlistConfig{
		Enabled:  enabled,
		Entries:  slices.Clone(candidate.Allowlist.Entries),
		Patterns: slices.Clone(candidate.Allowlist.Patterns),
	}
	cm.publishConfigLocked(published)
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
	return cm.saveConfigLocked(cloneConfig(cm.config))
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

// reloadDebounce 合并外部保存产生的多个文件事件；有上限，不会无限推迟。
const reloadDebounce = 100 * time.Millisecond

type ConfigReloadStatus struct {
	Revision    string    `json:"revision"`
	LastAttempt time.Time `json:"lastAttempt"`
	LastSuccess time.Time `json:"lastSuccess"`
	Error       string    `json:"error,omitempty"`
}

func (cm *ConfigManager) GetReloadStatus() ConfigReloadStatus {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	status := cm.reloadStatus
	status.Revision = combinedConfigDigest(cm.persistedDigest, cm.splitPersistedDigest)
	return status
}

// reloadFromDisk 热重载（watcher 触发）：在临时候选中解码与校验，
// 成功才发布；任何失败保留最后一次有效快照并记录明确错误。
// 运行期间目标文件短暂缺失或内容不完整时同样保留有效快照；
// 后续有效文件出现时自然恢复（事件会再次触发重载）。
func (cm *ConfigManager) reloadFromDisk() (reloadErr error) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.reloadStatus.LastAttempt = time.Now().UTC()
	defer func() {
		if reloadErr != nil {
			cm.reloadStatus.Error = reloadErr.Error()
		} else {
			cm.reloadStatus.Error = ""
			cm.reloadStatus.LastSuccess = cm.reloadStatus.LastAttempt
		}
	}()
	data, err := os.ReadFile(cm.configFile)
	if os.IsNotExist(err) {
		log.Printf("[Config-Watcher] 警告: 配置文件暂时缺失，保留当前有效快照: %v", err)
		return fmt.Errorf("配置文件暂时缺失，保留当前有效快照: %w", err)
	}
	if err != nil {
		return err
	}
	splitFiles, splitDigests, err := cm.readSplitFilesFromDisk(true)
	if err != nil {
		log.Printf("[Config-Watcher] 警告: %v", err)
		return err
	}
	published, err := cm.applyConfigWithSplitLocked(data, splitFiles, splitDigests)
	if err != nil {
		return err
	}
	// 每分钟 resync 会重复读到同一份配置；摘要未变时 applyConfigWithSplitLocked
	// 不会发布新快照，此时不能再报"配置已重载"，否则日志被空重载淹没。
	if published {
		log.Printf("[Config-Watcher] 配置已重载")
	}
	return nil
}

// watcherTargetPath 目标配置文件的规范化绝对路径（事件过滤基准）。
func (cm *ConfigManager) watcherTargetPath() string {
	abs, err := filepath.Abs(cm.configFile)
	if err != nil {
		return filepath.Clean(cm.configFile)
	}
	return filepath.Clean(abs)
}

func (cm *ConfigManager) watcherSettingsDirPath() string {
	return filepath.Join(filepath.Dir(cm.watcherTargetPath()), settingsSubdirName)
}

func sameWatcherPath(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// ensureSettingsDirWatched 若 .config/settings 目录存在且 watcher 运行中，确保其加入监听。
func (cm *ConfigManager) ensureSettingsDirWatched() {
	cm.watcherMu.Lock()
	defer cm.watcherMu.Unlock()
	if cm.watcher == nil {
		return
	}
	dir := cm.watcherSettingsDirPath()
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return
	}
	if err := cm.watcher.Add(dir); err != nil {
		log.Printf("[Config-Watcher] 警告: 监听拆分配置目录失败: %v", err)
	}
}

// isRelevantWatcherEvent 判断事件是否指向主配置文件、拆分配置目录或拆分配置文件：
// 按规范化后的路径比较（Windows 大小写不敏感），忽略临时文件与备份。
// 原子替换会以 Create + Rename 组合出现，外部编辑器以 Write/Create 出现，
// 短暂删除以 Remove 出现（后续文件恢复时 Create 再触发）。
func (cm *ConfigManager) isRelevantWatcherEvent(eventPath string) bool {
	abs, err := filepath.Abs(eventPath)
	if err != nil {
		abs = eventPath
	}
	abs = filepath.Clean(abs)
	if sameWatcherPath(abs, cm.watcherTargetPath()) {
		return true
	}
	settingsDir := cm.watcherSettingsDirPath()
	if sameWatcherPath(abs, settingsDir) {
		cm.ensureSettingsDirWatched()
		return true
	}
	for _, name := range splitFileNames {
		if sameWatcherPath(abs, filepath.Join(settingsDir, name)) {
			return true
		}
	}
	return false
}

// startWatcher 监听配置所在目录及 settings 子目录（而非目标文件本身——原子替换会改变文件
// 对象，监听文件的句柄会失效），按目标路径过滤事件，合并短时间事件后重载。
func (cm *ConfigManager) startWatcher() error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	cm.watcherMu.Lock()
	cm.watcher = watcher
	cm.watcherMu.Unlock()

	if err := watcher.Add(filepath.Dir(cm.watcherTargetPath())); err != nil {
		cm.watcherMu.Lock()
		_ = watcher.Close()
		cm.watcher = nil
		cm.watcherMu.Unlock()
		return err
	}
	cm.ensureSettingsDirWatched()

	cm.workers.Add(1)
	go cm.watchLoop(watcher.Events, watcher.Errors)
	return nil
}

// watchLoop 是 watcher 事件主循环：事件合并（防抖）后重载目标文件。
func (cm *ConfigManager) watchLoop(events <-chan fsnotify.Event, watcherErrors <-chan error) {
	defer cm.workers.Done()
	var debounce *time.Timer
	var debounceC <-chan time.Time
	resync := time.NewTicker(time.Minute)
	defer resync.Stop()
	reload := func() {
		if err := cm.reloadFromDisk(); err != nil {
			log.Printf("[Config-Watcher] 警告: 配置重载失败: %v", err)
		}
	}
	defer func() {
		if debounce != nil {
			debounce.Stop()
		}
	}()

	for {
		select {
		case <-cm.stopChan:
			return
		case <-debounceC:
			debounceC = nil
			// 防抖重载归 watcher 自己执行，Close 能等待它完成，不遗留 AfterFunc 回调。
			log.Printf("[Config-Watcher] 检测到配置文件变化，重载配置...")
			reload()
		case <-resync.C:
			reload()
		case event, ok := <-events:
			if !ok {
				events = nil
				reload()
				continue
			}
			// 只关心目标文件的变化（Write/Create/Rename/Remove）。
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			if !cm.isRelevantWatcherEvent(event.Name) {
				continue
			}
			// 首个事件启动固定合并窗口，持续写入不会无限推迟重载。
			if debounceC != nil {
				continue
			}
			if debounce == nil {
				debounce = time.NewTimer(reloadDebounce)
			} else {
				debounce.Reset(reloadDebounce)
			}
			debounceC = debounce.C
		case err, ok := <-watcherErrors:
			if !ok {
				watcherErrors = nil
				continue
			}
			log.Printf("[Config-Watcher] 警告: 文件监听错误: %v", err)
			reload()
		}
	}
}

// Close 关闭 ConfigManager 并释放资源（幂等，可安全多次调用）。
// watcher 与生命周期工作先于下游资源退出。
func (cm *ConfigManager) Close() error {
	cm.closeOnce.Do(func() {
		// 通知所有 goroutine 停止
		if cm.stopChan != nil {
			close(cm.stopChan)
		}

		// 关闭文件监听器
		cm.watcherMu.Lock()
		if cm.watcher != nil {
			cm.closeErr = cm.watcher.Close()
			cm.watcher = nil
		}
		cm.watcherMu.Unlock()
		cm.workers.Wait()
	})
	return cm.closeErr
}
