package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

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

func (cm *ConfigManager) checkSplitRevisionsLocked(expected map[string]string, targets []string) error {
	for _, name := range targets {
		exp := ""
		if expected != nil {
			exp = expected[name]
		}
		data, err := os.ReadFile(cm.splitFilePath(name))
		if errors.Is(err, os.ErrNotExist) {
			if exp == "" {
				continue
			}
			return fmt.Errorf("配置文件 %s 已被移走或删除: %w", name, ErrConfigConflict)
		}
		if err != nil {
			return fmt.Errorf("核对配置文件 %s 版本失败: %w", name, err)
		}
		if configDigest(data) != exp {
			return fmt.Errorf("磁盘配置 %s 已变化，请等待重载并刷新后重试: %w", name, ErrConfigConflict)
		}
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
