package config

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/atomicfile"
)

const (
	keyRecoveryTime = 3 * time.Minute
	maxFailureCount = 3
)

// NewConfigManager 创建配置管理器
func NewConfigManager(configFile string) (*ConfigManager, error) {
	cm := &ConfigManager{
		configFile:           configFile,
		failedKeysCache:      make(map[string]*FailedKey),
		keyRecoveryTime:      keyRecoveryTime,
		maxFailureCount:      maxFailureCount,
		stopChan:             make(chan struct{}),
		disguiseChanges:      make(chan struct{}, 1),
		splitPersistedDigest: make(map[string]string, len(splitFileNames)),
	}

	// 加载配置
	if err := cm.loadConfig(); err != nil {
		return nil, err
	}
	cm.reloadStatus.LastSuccess = time.Now().UTC()

	// 启动文件监听（失败显式返回：配置热重载是部署行为的一部分，
	// 静默降级会让"改了配置不生效"难以排查）
	if err := cm.startWatcher(); err != nil {
		return nil, errors.Join(fmt.Errorf("启动配置文件监听失败: %w", err), cm.Close())
	}

	// 启动定期清理
	cm.workers.Add(2)
	go cm.cleanupExpiredFailures()
	go cm.startChannelLifecycleWorker()

	return cm, nil
}

// configDigest 计算配置内容的摘要（仅用于版本比较，不输出配置原文）。
func configDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// loadConfig 启动加载：文件不存在时创建默认配置；存在时在临时候选中
// 解码、迁移、校验，全部通过才发布为当前快照。
func (cm *ConfigManager) loadConfig() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	data, err := os.ReadFile(cm.configFile)
	if os.IsNotExist(err) {
		return cm.createDefaultConfig()
	}
	if err != nil {
		return err
	}
	splitFiles, splitDigests, err := cm.readSplitFilesFromDisk(false)
	if err != nil {
		return err
	}
	_, err = cm.applyConfigWithSplitLocked(data, splitFiles, splitDigests)
	return err
}

// 启动和热重载共用迁移与发布路径；摘要未变化时不重复发布。
func (cm *ConfigManager) applyConfigWithSplitLocked(
	data []byte,
	splitFiles map[string][]byte,
	splitDigests map[string]string,
) (published bool, err error) {
	cm.ensureSplitDigestsMapLocked()
	digest := configDigest(data)
	if digest == cm.persistedDigest && splitDigestsMatch(cm.splitPersistedDigest, splitDigests) {
		return false, nil
	}
	candidate, needSaveMain, splitNeedSave, err := prepareCandidate(data, splitFiles, true)
	if err != nil {
		return false, err
	}
	inheritRuntimePromotions(&candidate, cm.config)
	// 历史 Key 存在指标库时，用库里的注册项补齐候选（配置文件里已不含它们）。
	// 待同步快照是完整的已提交结果，不能再与可能过时的数据库合并。
	if cm.historicalKeysReady && cm.historicalKeyStore != nil && !candidate.HistoricalKeysPending {
		needsSync := false
		if mergeErr := cm.mergeHistoricalKeysLocked(&candidate, &needsSync); mergeErr != nil {
			return false, fmt.Errorf("读取历史 Key 失败，未发布新配置: %w", mergeErr)
		}
		candidate.HistoricalKeysPending = needsSync
	}
	var stored *AllowlistEntrySnapshot
	if cm.allowlistReady && cm.allowlistStore != nil {
		previous, migrate, mergeErr := cm.mergeAllowlistLocked(&candidate)
		if mergeErr != nil {
			return false, mergeErr
		}
		stored = &previous
		needSaveMain = needSaveMain || migrate
	}
	needSaveSplit := len(splitNeedSave) > 0
	if needSaveMain || needSaveSplit || cm.historicalKeysReady && (candidate.HistoricalKeysPending || historicalKeysChanged(cm.config, candidate)) {
		err := cm.saveConfigRevisionWithOptionsLocked(candidate, digest, splitDigests, stored, false)
		return err == nil || IsCommittedError(err), err
	}
	cm.publishConfigLocked(candidate)
	cm.persistedDigest = digest
	cm.allowlistConfigDrift = false
	for _, name := range splitFileNames {
		cm.splitPersistedDigest[name] = splitDigests[name]
	}
	return true, nil
}

// createDefaultConfig 创建默认配置
func (cm *ConfigManager) createDefaultConfig() error {
	defaultConfig := Config{
		FuzzyModeEnabled:      true,
		CircuitBreakerEnabled: true,
		Insights:              DefaultInsightsSettings(),
		OfficialSkills:        DefaultOfficialSkillsSettings(),
		Settings: SettingsConfig{
			Schedules:     DefaultScheduleSettings(),
			Prompts:       PromptSettings{Entries: []PromptEntry{}},
			AI:            DefaultGlobalAISettings(),
			ContentSafety: DefaultContentSafetyConfig(),
		},
	}
	for _, set := range defaultConfig.channelSets() {
		*set.upstreams = []UpstreamConfig{}
		*set.pools = []ChannelPool{defaultChannelPool()}
		*set.loadBalance = "failover"
	}

	if _, err := migrateManagedSettings(&defaultConfig, nil, nil); err != nil {
		return fmt.Errorf("迁移旧环境配置失败: %w", err)
	}
	defaultConfig.SchemaVersion = currentConfigSchema
	defaultConfig.ClientDisguiseByProtocol = defaultClientDisguises()
	if err := os.MkdirAll(filepath.Dir(cm.configFile), 0755); err != nil {
		return err
	}

	return cm.saveConfigLocked(defaultConfig)
}

// 历史 Key 迁移：换 Key 后仍需聚合统计的旧 Key 属运行时数据。
// 稳态由指标库按渠道稳定 ID 保存；提交期间用配置中的待同步快照保证可恢复。
// HistoricalKeyStore 按协议与渠道稳定 ID 保存历史 API Key。
type HistoricalKeyStore interface {
	LoadHistoricalKeys(kind string) (map[string][]string, error)
	SaveHistoricalKeys(kind string, channelID string, keys []string) error
	DeleteHistoricalKeys(kind string, channelID string) error
}

// SetHistoricalKeyStore 由装配层注入指标库。
// 指标持久化关闭时不注入，历史 Key 继续随配置保存，避免无库可放时丢数据。
func (cm *ConfigManager) SetHistoricalKeyStore(store HistoricalKeyStore) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.historicalKeyStore = store
}

// SyncHistoricalKeys 启动同步：恢复待提交快照，或合并配置与指标库中的历史 Key。
func (cm *ConfigManager) SyncHistoricalKeys() error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	if cm.historicalKeyStore == nil {
		return nil
	}

	candidate := cloneConfig(cm.config)
	needsCommit := candidate.HistoricalKeysPending
	if !candidate.HistoricalKeysPending {
		if err := cm.mergeHistoricalKeysLocked(&candidate, &needsCommit); err != nil {
			return err
		}
	}
	wasReady := cm.historicalKeysReady
	cm.historicalKeysReady = true
	if !needsCommit {
		cm.publishConfigLocked(candidate)
		return nil
	}
	// 首次迁移也先落盘完整快照，数据库失败时可以按同一提交继续恢复。
	candidate.HistoricalKeysPending = true
	err := cm.saveConfigLocked(candidate)
	if err != nil && !IsCommittedError(err) {
		cm.historicalKeysReady = wasReady
	}
	return err
}

// mergeHistoricalKeysLocked 用指标库补齐候选配置的历史 Key。
// dirty 表示需要剥离配置内的历史 Key，或修正数据库中的历史 Key 注册项。
func (cm *ConfigManager) mergeHistoricalKeysLocked(candidate *Config, dirty *bool) error {
	store := cm.historicalKeyStore
	if store == nil {
		return nil
	}
	for _, set := range candidate.channelSets() {
		stored, err := store.LoadHistoricalKeys(set.kind)
		if err != nil {
			return err
		}
		activeIDs := make(map[string]bool, len(*set.upstreams))
		for index := range *set.upstreams {
			channel := &(*set.upstreams)[index]
			if channel.Status == ChannelStatusDeleted {
				continue
			}
			channelID := channel.ID
			activeIDs[channelID] = true
			if len(channel.HistoricalAPIKeys) > 0 {
				*dirty = true
			}
			merged := mergeUniqueNonEmpty(channel.HistoricalAPIKeys, stored[channelID])
			if !slices.Equal(merged, stored[channelID]) {
				*dirty = true
			}
			channel.HistoricalAPIKeys = merged
		}
		for channelID, keys := range stored {
			if !activeIDs[channelID] && len(keys) > 0 {
				*dirty = true
			}
		}
	}
	return nil
}

// syncHistoricalKeysToStoreLocked 将已提交的完整快照同步到数据库。
// 以数据库实际值比较，重复执行会继续完成中断的写入和删除。
func (cm *ConfigManager) syncHistoricalKeysToStoreLocked(next Config) error {
	store := cm.historicalKeyStore
	if store == nil {
		return nil
	}
	for _, set := range next.channelSets() {
		kind := set.kind
		afterChannels := historicalKeysByChannelID(*set.upstreams)
		before, err := store.LoadHistoricalKeys(kind)
		if err != nil {
			return fmt.Errorf("读取 %s 历史 Key 失败: %w", kind, err)
		}
		for channelID, keys := range afterChannels {
			if slices.Equal(keys, before[channelID]) {
				continue
			}
			if err := store.SaveHistoricalKeys(kind, channelID, keys); err != nil {
				return err
			}
		}
		// before 有、after 没有：渠道被删除或历史 Key 被清空，需要清理注册项。
		for channelID, keys := range before {
			if _, exists := afterChannels[channelID]; exists || len(keys) == 0 {
				continue
			}
			if err := store.DeleteHistoricalKeys(kind, channelID); err != nil {
				return err
			}
		}
	}
	return nil
}

// 仅在存在历史 Key 时建索引。切片在当前事务中只读，删除占位不参与同步。
func historicalKeysByChannelID(channels []UpstreamConfig) map[string][]string {
	var result map[string][]string
	for i := range channels {
		channel := &channels[i]
		if channel.Status == ChannelStatusDeleted || len(channel.HistoricalAPIKeys) == 0 {
			continue
		}
		if result == nil {
			result = make(map[string][]string)
		}
		result[channel.ID] = channel.HistoricalAPIKeys
	}
	return result
}

func historicalKeysChanged(before, after Config) bool {
	previous := before.channelSets()
	for i, set := range after.channelSets() {
		oldKeys := historicalKeysByChannelID(*previous[i].upstreams)
		newKeys := historicalKeysByChannelID(*set.upstreams)
		if !maps.EqualFunc(oldKeys, newKeys, slices.Equal[[]string]) {
			return true
		}
	}
	return false
}

// finishHistoricalKeysLocked 仅在完整快照已经落盘后执行。
// 同步或替换失败时保留待同步标记；若替换已提交而目录同步失败，内存跟随磁盘。
// 调用方统一按“已提交但收尾失败”报告，不能回滚业务操作。
func (cm *ConfigManager) finishHistoricalKeysLocked() error {
	if err := cm.syncHistoricalKeysToStoreLocked(cm.config); err != nil {
		return err
	}
	persisted := cm.config
	persisted.HistoricalKeysPending = false
	stripRuntimeChannelFields(&persisted, true)
	if cm.allowlistReady && cm.allowlistStore != nil {
		clearAllowlistEntriesForDisk(&persisted)
	}
	data, err := marshalCoreConfig(persisted)
	if err != nil {
		return err
	}
	if err := cm.checkDiskRevisionLocked(cm.persistedDigest); err != nil {
		return err
	}
	err = atomicfile.Write(cm.configFile, data, atomicfile.Options{TempPrefix: ".config-", Mode: 0600})
	if err == nil || atomicfile.IsCommitted(err) {
		cm.config.HistoricalKeysPending = false
		cm.publishReadSnapshotLocked()
		cm.persistedDigest = configDigest(data)
	}
	return err
}

func mergeUniqueNonEmpty(primary, extra []string) []string {
	merged := make([]string, 0, len(primary)+len(extra))
	seen := make(map[string]struct{}, len(primary)+len(extra))
	for _, group := range [][]string{primary, extra} {
		for _, item := range group {
			if item == "" {
				continue
			}
			if _, exists := seen[item]; exists {
				continue
			}
			seen[item] = struct{}{}
			merged = append(merged, item)
		}
	}
	return merged
}

const (
	settingsSubdirName      = "settings"
	splitFilePrompts        = "prompts.json"
	splitFileExtensions     = "extensions.json"
	splitFileInsights       = "insights.json"
	splitFileOfficialSkills = "official-skills.json"
)

var splitFileNames = []string{
	splitFilePrompts,
	splitFileExtensions,
	splitFileInsights,
	splitFileOfficialSkills,
}

// coreSettingsDisk 对应落盘到 config.json 中的 settings 子集。
// prompts 与 extensions 拆分到 .config/settings/，但仍保留在内存 SettingsConfig 与 API 响应中。
type coreSettingsDisk struct {
	Schedules     ScheduleSettings    `json:"schedules"`
	Network       NetworkSettings     `json:"network"`
	AI            GlobalAISettings    `json:"ai"`
	ContentSafety ContentSafetyConfig `json:"contentSafety"`
	Disguise      DisguiseSettings    `json:"disguise"`
	Gateway       GatewaySettings     `json:"gateway"`
}

func (cm *ConfigManager) settingsDir() string {
	return filepath.Join(filepath.Dir(cm.configFile), settingsSubdirName)
}

func (cm *ConfigManager) splitFilePath(name string) string {
	return filepath.Join(cm.settingsDir(), name)
}

func (cm *ConfigManager) ensureSplitDigestsMapLocked() {
	if cm.splitPersistedDigest == nil {
		cm.splitPersistedDigest = make(map[string]string, len(splitFileNames))
	}
}

// marshalCoreConfig 序列化写入 config.json 的核心部分，不包含已拆分的四个域配置文件。
func marshalCoreConfig(cfg Config) ([]byte, error) {
	cfg.Insights = InsightsSettings{}
	cfg.OfficialSkills = OfficialSkillsSettings{}
	type configAlias Config
	alias := configAlias(cfg)
	disk := struct {
		*configAlias
		Settings coreSettingsDisk `json:"settings"`
	}{
		configAlias: &alias,
		Settings: coreSettingsDisk{
			Schedules:     cfg.Settings.Schedules,
			Network:       cfg.Settings.Network,
			AI:            cfg.Settings.AI,
			ContentSafety: cfg.Settings.ContentSafety,
			Disguise:      cfg.Settings.Disguise,
			Gateway:       cfg.Settings.Gateway,
		},
	}
	return json.MarshalIndent(disk, "", "  ")
}

func marshalSplitFile(cfg Config, name string) ([]byte, error) {
	switch name {
	case splitFilePrompts:
		return json.MarshalIndent(cfg.Settings.Prompts, "", "  ")
	case splitFileExtensions:
		return json.MarshalIndent(cfg.Settings.Extensions, "", "  ")
	case splitFileInsights:
		return json.MarshalIndent(cfg.Insights, "", "  ")
	case splitFileOfficialSkills:
		return json.MarshalIndent(cfg.OfficialSkills, "", "  ")
	default:
		return nil, fmt.Errorf("未知的拆分配置文件: %s", name)
	}
}

func marshalAllSplitFiles(cfg Config) (map[string][]byte, error) {
	result := make(map[string][]byte, len(splitFileNames))
	for _, name := range splitFileNames {
		data, err := marshalSplitFile(cfg, name)
		if err != nil {
			return nil, fmt.Errorf("序列化 %s 失败: %w", name, err)
		}
		result[name] = data
	}
	return result, nil
}

// readSplitFilesFromDisk 读取 .config/settings/*.json；requireExisting 为 true（热重载场景）时，
// 若原先已存在的拆分文件突然缺失，则报错保留当前有效快照，避免编辑器删建过程覆盖为默认值。
func (cm *ConfigManager) readSplitFilesFromDisk(requireExisting bool) (map[string][]byte, map[string]string, error) {
	files := make(map[string][]byte, len(splitFileNames))
	digests := make(map[string]string, len(splitFileNames))
	for _, name := range splitFileNames {
		path := cm.splitFilePath(name)
		data, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			if requireExisting && cm.splitPersistedDigest[name] != "" {
				return nil, nil, fmt.Errorf("拆分配置文件 %s 暂时缺失，保留当前有效快照: %w", name, err)
			}
			digests[name] = ""
			continue
		}
		if err != nil {
			return nil, nil, fmt.Errorf("读取拆分配置文件 %s 失败: %w", name, err)
		}
		files[name] = data
		digests[name] = configDigest(data)
	}
	return files, digests, nil
}

// applySplitFilesToCandidate 将拆分文件解码覆盖到候选配置上；
// 若某个拆分文件不存在，保留从旧 config.json 读入或默认的值，并标记需要落盘生成该拆分文件。
func applySplitFilesToCandidate(
	candidate *Config,
	splitFiles map[string][]byte,
	allowRelativeSkillsDir bool,
) (map[string]bool, error) {
	splitNeedSave := make(map[string]bool, len(splitFileNames))

	if raw, exists := splitFiles[splitFilePrompts]; exists {
		var prompts PromptSettings
		if err := decodeStrictConfigJSON(raw, &prompts); err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", splitFilePrompts, err)
		}
		candidate.Settings.Prompts = prompts
	} else {
		splitNeedSave[splitFilePrompts] = true
	}
	if candidate.Settings.Prompts.Entries == nil {
		candidate.Settings.Prompts.Entries = []PromptEntry{}
	}

	if raw, exists := splitFiles[splitFileExtensions]; exists {
		var ext ExtensionsSettings
		if err := decodeStrictConfigJSON(raw, &ext); err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", splitFileExtensions, err)
		}
		candidate.Settings.Extensions = ext
	} else {
		splitNeedSave[splitFileExtensions] = true
	}
	// 先确定生效来源。相对路径仅在本机加载时迁移，导入不能猜测原机器的工作目录。
	ext := NormalizeExtensionsSettings(candidate.Settings.Extensions)
	if ext.SkillsDir != "" && !filepath.IsAbs(ext.SkillsDir) {
		if !allowRelativeSkillsDir {
			return nil, proxyConfigErrorf("extensions.skillsDir 必须是当前系统的绝对路径或留空")
		}
		resolved, err := ResolveSkillsDir(ext.SkillsDir)
		if err != nil {
			return nil, err
		}
		ext.SkillsDir = resolved
	}
	if ext != candidate.Settings.Extensions {
		candidate.Settings.Extensions = ext
		splitNeedSave[splitFileExtensions] = true
	}

	// 已有文件独立覆盖默认值；可省略的字段随下次保存补齐，不为探测缺字段重复解码。
	insights := candidate.Insights
	if raw, exists := splitFiles[splitFileInsights]; exists {
		insights = DefaultInsightsSettings()
		if err := insights.UnmarshalJSON(raw); err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", splitFileInsights, err)
		}
	} else {
		splitNeedSave[splitFileInsights] = true
	}
	candidate.Insights = NormalizeInsightsSettings(insights)
	if candidate.Insights != insights {
		splitNeedSave[splitFileInsights] = true
	}

	official := candidate.OfficialSkills
	if raw, exists := splitFiles[splitFileOfficialSkills]; exists {
		official = DefaultOfficialSkillsSettings()
		if err := official.UnmarshalJSON(raw); err != nil {
			return nil, fmt.Errorf("解析 %s 失败: %w", splitFileOfficialSkills, err)
		}
	} else {
		splitNeedSave[splitFileOfficialSkills] = true
	}
	candidate.OfficialSkills = NormalizeOfficialSkillsSettings(official)
	if !officialSkillsSettingsEqual(candidate.OfficialSkills, official) {
		splitNeedSave[splitFileOfficialSkills] = true
	}

	return splitNeedSave, nil
}

func copySplitField(dst *Config, src Config, name string) {
	switch name {
	case splitFilePrompts:
		dst.Settings.Prompts.ActiveVersion = src.Settings.Prompts.ActiveVersion
		dst.Settings.Prompts.Entries = slices.Clone(src.Settings.Prompts.Entries)
	case splitFileExtensions:
		dst.Settings.Extensions = src.Settings.Extensions
	case splitFileInsights:
		dst.Insights = src.Insights
	case splitFileOfficialSkills:
		dst.OfficialSkills = cloneOfficialSkillsSettings(src.OfficialSkills)
	}
}

func (cm *ConfigManager) checkSplitRevisionsLocked(expected map[string]string) error {
	for _, name := range splitFileNames {
		if err := cm.checkSplitRevisionLocked(name, expected[name]); err != nil {
			return err
		}
	}
	return nil
}

func (cm *ConfigManager) checkSplitRevisionLocked(name, expected string) error {
	data, err := os.ReadFile(cm.splitFilePath(name))
	if errors.Is(err, os.ErrNotExist) {
		if expected == "" {
			return nil
		}
		return fmt.Errorf("配置文件 %s 已被移走或删除: %w", name, ErrConfigConflict)
	}
	if err != nil {
		return fmt.Errorf("核对配置文件 %s 版本失败: %w", name, err)
	}
	if configDigest(data) != expected {
		return fmt.Errorf("磁盘配置 %s 已变化，请等待重载并刷新后重试: %w", name, ErrConfigConflict)
	}
	return nil
}

func (cm *ConfigManager) backupSplitFile(name string) error {
	data, err := os.ReadFile(cm.splitFilePath(name))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取拆分配置文件 %s 失败: %w", name, err)
	}
	backupDir := filepath.Join(filepath.Dir(cm.configFile), "backups", settingsSubdirName)
	prefix := "settings-" + strings.TrimSuffix(name, ".json") + "-"
	return writeBackupFile(backupDir, prefix, data)
}

func writeBackupFile(backupDir, prefix string, data []byte) error {
	if err := os.MkdirAll(backupDir, 0o755); err != nil {
		return fmt.Errorf("创建备份目录失败: %w", err)
	}
	timestamp := time.Now().Format("2006-01-02T15-04-05.000000000")
	backup, err := os.CreateTemp(backupDir, prefix+timestamp+"-*.json")
	if err != nil {
		return fmt.Errorf("创建配置备份失败: %w", err)
	}
	_, writeErr := backup.Write(data)
	if err := errors.Join(writeErr, backup.Close()); err != nil {
		return fmt.Errorf("写入备份文件失败: %w", err)
	}
	return cleanupOldBackupsWithPrefix(backupDir, prefix)
}

func cleanupOldBackupsWithPrefix(backupDir, prefix string) error {
	entries, err := os.ReadDir(backupDir)
	if err != nil {
		return fmt.Errorf("读取配置备份目录失败: %w", err)
	}
	backups := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasPrefix(entry.Name(), prefix) && strings.HasSuffix(entry.Name(), ".json") {
			backups = append(backups, entry.Name())
		}
	}
	slices.Sort(backups)
	for _, name := range backups[:max(0, len(backups)-maxBackups)] {
		if err := os.Remove(filepath.Join(backupDir, name)); err != nil {
			return fmt.Errorf("清理旧配置备份失败: %w", err)
		}
	}
	return nil
}

func splitDigestsMatch(current, incoming map[string]string) bool {
	for _, name := range splitFileNames {
		if current[name] != incoming[name] {
			return false
		}
	}
	return true
}

func combinedConfigDigest(mainDigest string, splitDigests map[string]string) string {
	if len(splitDigests) == 0 {
		return mainDigest
	}
	parts := make([]string, 0, len(splitFileNames)+1)
	parts = append(parts, "config.json="+mainDigest)
	for _, name := range splitFileNames {
		parts = append(parts, name+"="+splitDigests[name])
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(sum[:])
}

const (
	// MaxConfigImportBytes 限制上传配置归档的体积上限（32 MiB）。
	MaxConfigImportBytes     = 32 << 20
	maxConfigZipUncompressed = 64 << 20
	maxConfigZipFiles        = 32
)

// ConfigImportResult 描述一次在线配置导入的结果。
type ConfigImportResult struct {
	ImportedFiles []string `json:"importedFiles"`
}

// ExportConfigZip 打包当前生效的核心配置与拆分配置文件（config.json + settings/*.json）。
// 放行条目由 SQLite 独立存储时，不随导出归档泄露。
func (cm *ConfigManager) ExportConfigZip() ([]byte, error) {
	snapshot := cm.prepareExportSnapshot()
	coreData, err := marshalCoreConfig(snapshot)
	if err != nil {
		return nil, err
	}
	splitData, err := marshalAllSplitFiles(snapshot)
	if err != nil {
		return nil, err
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writeEntry := func(name string, payload []byte) error {
		header := zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o600)
		w, err := zw.CreateHeader(&header)
		if err != nil {
			return err
		}
		_, err = w.Write(payload)
		return err
	}
	if err := writeEntry("config.json", coreData); err != nil {
		return nil, err
	}
	for _, name := range splitFileNames {
		if err := writeEntry(settingsSubdirName+"/"+name, splitData[name]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ImportConfigArchive 在线校验并替换运行中的配置（支持新版 .zip 归档与旧版单文件 config.json）。
// 仅在全部解码与校验通过后写入磁盘并发布新快照；失败时不改动当前运行配置。
func (cm *ConfigManager) ImportConfigArchive(raw []byte) (ConfigImportResult, error) {
	if len(raw) == 0 {
		return ConfigImportResult{}, proxyConfigErrorf("上传的配置文件为空")
	}
	if len(raw) > MaxConfigImportBytes {
		return ConfigImportResult{}, proxyConfigErrorf("上传的配置文件超过 %d MiB 上限", MaxConfigImportBytes>>20)
	}
	mainJSON, splitFiles, importedFiles, err := parseImportArchive(raw)
	if err != nil {
		return ConfigImportResult{}, err
	}

	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate, _, _, err := prepareCandidate(mainJSON, splitFiles, false)
	if err != nil {
		return ConfigImportResult{}, err
	}
	if cm.historicalKeysReady && cm.historicalKeyStore != nil && !candidate.HistoricalKeysPending {
		needsSync := false
		if mergeErr := cm.mergeHistoricalKeysLocked(&candidate, &needsSync); mergeErr != nil {
			return ConfigImportResult{}, fmt.Errorf("读取历史 Key 失败，未导入配置: %w", mergeErr)
		}
		candidate.HistoricalKeysPending = needsSync
	}
	var stored *AllowlistEntrySnapshot
	if cm.allowlistReady && cm.allowlistStore != nil {
		previous, _, mergeErr := cm.mergeAllowlistLocked(&candidate)
		if mergeErr != nil {
			return ConfigImportResult{}, mergeErr
		}
		stored = &previous
	}
	if err := cm.saveConfigRevisionWithOptionsLocked(candidate, cm.persistedDigest, cm.splitPersistedDigest, stored, true); err != nil {
		return ConfigImportResult{ImportedFiles: importedFiles}, err
	}
	return ConfigImportResult{ImportedFiles: importedFiles}, nil
}

func parseImportArchive(raw []byte) ([]byte, map[string][]byte, []string, error) {
	if !bytes.HasPrefix(raw, []byte("PK")) {
		return raw, nil, []string{"config.json"}, nil
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, nil, nil, proxyConfigErrorf("无法解压配置归档: %v", err)
	}
	if len(zr.File) > maxConfigZipFiles {
		return nil, nil, nil, proxyConfigErrorf("配置归档包含过多文件（最多 %d 个）", maxConfigZipFiles)
	}

	entries, err := extractSafeZipFiles(zr)
	if err != nil {
		return nil, nil, nil, err
	}
	entries = stripSingleWrapperDir(entries)

	mainJSON, ok := entries["config.json"]
	if !ok {
		return nil, nil, nil, proxyConfigErrorf("配置归档缺少 config.json")
	}
	splitFiles := make(map[string][]byte, len(splitFileNames))
	imported := []string{"config.json"}
	for name, content := range entries {
		if name == "config.json" {
			continue
		}
		splitName, isSettings := strings.CutPrefix(name, settingsSubdirName+"/")
		if !isSettings || !slices.Contains(splitFileNames, splitName) {
			return nil, nil, nil, proxyConfigErrorf("配置归档包含未受支持的文件: %s", name)
		}
		splitFiles[splitName] = content
		imported = append(imported, name)
	}
	slices.Sort(imported[1:])
	return mainJSON, splitFiles, imported, nil
}

func extractSafeZipFiles(zr *zip.Reader) (map[string][]byte, error) {
	entries := make(map[string][]byte, len(zr.File))
	seenLower := make(map[string]struct{}, len(zr.File))
	var total uint64
	for _, f := range zr.File {
		name := f.Name
		if strings.HasPrefix(name, "__MACOSX/") || strings.HasSuffix(name, "/") {
			continue
		}
		if strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || path.IsAbs(name) {
			return nil, proxyConfigErrorf("配置归档包含非法路径: %s", name)
		}
		cleaned := path.Clean(name)
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
			return nil, proxyConfigErrorf("配置归档包含非法路径: %s", name)
		}
		if !f.Mode().IsRegular() {
			return nil, proxyConfigErrorf("配置归档不支持符号链接或特殊文件: %s", name)
		}
		if f.UncompressedSize64 > maxConfigZipUncompressed || total+f.UncompressedSize64 > maxConfigZipUncompressed {
			return nil, proxyConfigErrorf("配置归档解压后超过 %d MiB 上限", maxConfigZipUncompressed>>20)
		}
		lower := strings.ToLower(cleaned)
		if _, dup := seenLower[lower]; dup {
			return nil, proxyConfigErrorf("配置归档包含重复文件: %s", cleaned)
		}
		seenLower[lower] = struct{}{}

		rc, err := f.Open()
		if err != nil {
			return nil, proxyConfigErrorf("读取归档条目 %s 失败: %v", cleaned, err)
		}
		data, readErr := io.ReadAll(io.LimitReader(rc, int64(f.UncompressedSize64)+1))
		closeErr := rc.Close()
		if err := errors.Join(readErr, closeErr); err != nil {
			return nil, proxyConfigErrorf("读取归档条目 %s 失败: %v", cleaned, err)
		}
		if uint64(len(data)) != f.UncompressedSize64 {
			return nil, proxyConfigErrorf("归档条目 %s 大小不匹配", cleaned)
		}
		total += uint64(len(data))
		entries[cleaned] = data
	}
	return entries, nil
}

// stripSingleWrapperDir 兼容用户解压后再把整个文件夹重新打包的情况（仅在全部文件共享同一顶层目录且根目录无 config.json 时剥离）。
func stripSingleWrapperDir(entries map[string][]byte) map[string][]byte {
	if _, hasRoot := entries["config.json"]; hasRoot || len(entries) == 0 {
		return entries
	}
	var prefix string
	for name := range entries {
		head, _, hasSlash := strings.Cut(name, "/")
		if !hasSlash || head == "" {
			return entries
		}
		if prefix == "" {
			prefix = head + "/"
		} else if !strings.HasPrefix(name, prefix) {
			return entries
		}
	}
	stripped := make(map[string][]byte, len(entries))
	for name, data := range entries {
		stripped[strings.TrimPrefix(name, prefix)] = data
	}
	return stripped
}
