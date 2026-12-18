package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"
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
		_ = cm.Close()
		return nil, fmt.Errorf("启动配置文件监听失败: %w", err)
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

// applyConfigDataLocked 统一启动和热重载的校验、迁移回写与快照发布。
// 摘要去重避免自身提交触发重复迁移。只有提交点前的失败保留旧快照。
// published 表示本次是否真的发布了新快照（摘要未变时为 false；直接发布或回写后发布时为 true），
// 供热重载区分"配置真的变了"与每分钟的无变化重同步。
func (cm *ConfigManager) applyConfigDataLocked(data []byte) (published bool, err error) {
	splitFiles, splitDigests, err := cm.readSplitFilesFromDisk(false)
	if err != nil {
		return false, err
	}
	return cm.applyConfigWithSplitLocked(data, splitFiles, splitDigests)
}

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
	candidate, needSaveMain, splitNeedSave, err := cm.prepareCandidateWithSplit(data, splitFiles, true)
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
			AI:            DefaultGlobalAISettings(),
			ContentSafety: DefaultContentSafetyConfig(),
			Disguise:      DisguiseSettings{AutoUpdateFromRegistry: true},
		},
	}
	for _, set := range defaultConfig.channelSets() {
		*set.upstreams = []UpstreamConfig{}
		*set.pools = []ChannelPool{defaultChannelPool()}
		*set.loadBalance = "failover"
	}

	if _, err := migrateManagedSettings(&defaultConfig, []byte(`{}`)); err != nil {
		return fmt.Errorf("迁移旧环境配置失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(cm.configFile), 0755); err != nil {
		return err
	}

	return cm.saveConfigLocked(defaultConfig)
}
