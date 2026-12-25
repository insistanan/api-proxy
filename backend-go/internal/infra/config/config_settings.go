package config

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func (cm *ConfigManager) GetSettings() SettingsConfig {
	snapshot := cm.readSnapshot()
	return cloneSettingsConfig(snapshot.config.Settings)
}

// GetDisguiseSettings 版本轮询只需伪装设置，不复制提示词和安全规则。
func (cm *ConfigManager) GetDisguiseSettings() DisguiseSettings {
	settings := cm.readSnapshot().config.Settings.Disguise
	settings.IdentityPatterns = slices.Clone(settings.IdentityPatterns)
	return settings
}

func (cm *ConfigManager) GetGlobalAISettings() GlobalAISettings {
	return cm.readSnapshot().config.Settings.AI
}

// normalizeDisguiseSettings 规整伪装设置：trim 版本号、清洗指纹正则列表（去空行）。
// 校验（版本格式、正则编译）由 validateSettings / ValidateDisguiseSettings 负责。
func normalizeDisguiseSettings(disguise DisguiseSettings) DisguiseSettings {
	disguise.ClaudeCodeVersion = strings.TrimSpace(disguise.ClaudeCodeVersion)
	disguise.CodexVersion = strings.TrimSpace(disguise.CodexVersion)
	disguise.AntigravityVersion = strings.TrimSpace(disguise.AntigravityVersion)
	disguise.OpenCodeVersion = strings.TrimSpace(disguise.OpenCodeVersion)
	patterns := make([]string, 0, len(disguise.IdentityPatterns))
	for _, pattern := range disguise.IdentityPatterns {
		pattern = strings.TrimSpace(pattern)
		if pattern != "" {
			patterns = append(patterns, pattern)
		}
	}
	disguise.IdentityPatterns = patterns
	return disguise
}

// SettingsPatch 仅替换已提交分类；Gateway 保留分类内的部分更新语义。
type SettingsPatch struct {
	Network                       *NetworkSettings     `json:"network"`
	AI                            *GlobalAISettings    `json:"ai"`
	ContentSafety                 *ContentSafetyConfig `json:"contentSafety"`
	ExpectedContentSafetyRevision *string              `json:"expectedContentSafetyRevision,omitempty"`
	Disguise                      *DisguiseSettings    `json:"disguise"`
	Gateway                       *json.RawMessage     `json:"gateway"`
	Prompts                       *PromptSettings      `json:"prompts"`
	Extensions                    *ExtensionsSettings  `json:"extensions"`
	Schedules                     *ScheduleSettings    `json:"schedules"`

	// 目录迁移先于配置提交，提交时必须仍对应同一份扩展设置。
	ExpectedExtensions *ExtensionsSettings `json:"-"`
}

func (p *SettingsPatch) UnmarshalJSON(data []byte) error {
	type plain SettingsPatch
	return decodeStrictConfigJSON(data, (*plain)(p))
}

func (cm *ConfigManager) PatchSettings(patch SettingsPatch) error {
	return cm.mutateConfig(func(candidate *Config) error {
		if patch.ExpectedExtensions != nil && *patch.ExpectedExtensions != candidate.Settings.Extensions {
			return fmt.Errorf("扩展设置已变化，请刷新后重试: %w", ErrConfigConflict)
		}
		if patch.ContentSafety != nil && patch.ExpectedContentSafetyRevision != nil {
			currentRev, err := ContentSafetyFingerprint(candidate.Settings.ContentSafety)
			if err != nil {
				return err
			}
			if strings.TrimSpace(*patch.ExpectedContentSafetyRevision) != currentRev {
				return fmt.Errorf("内容安全设置已被其他页面或操作更新，请先刷新核对后再保存: %w", ErrConfigConflict)
			}
		}
		if patch.Network == nil && patch.AI == nil && patch.ContentSafety == nil && patch.Disguise == nil && patch.Gateway == nil && patch.Prompts == nil && patch.Extensions == nil && patch.Schedules == nil {
			return proxyConfigErrorf("至少需要提交一个设置分类")
		}
		settings := &candidate.Settings
		if patch.Network != nil {
			settings.Network = *patch.Network
			settings.Network.UpstreamProxyURL = strings.TrimSpace(settings.Network.UpstreamProxyURL)
		}
		if patch.AI != nil {
			settings.AI = *patch.AI
		}
		if patch.ContentSafety != nil {
			settings.ContentSafety = cloneContentSafetyConfig(*patch.ContentSafety)
		}
		if patch.Disguise != nil {
			settings.Disguise = normalizeDisguiseSettings(*patch.Disguise)
		}
		if patch.Gateway != nil {
			if err := decodeValueSettings(*patch.Gateway, &settings.Gateway); err != nil {
				return proxyConfigErrorf("无效的请求与日志设置: %v", err)
			}
		}
		if patch.Prompts != nil {
			settings.Prompts = NormalizePromptSettings(*patch.Prompts, settings.Prompts)
		}
		if patch.Extensions != nil {
			settings.Extensions = NormalizeExtensionsSettings(*patch.Extensions)
		}
		if patch.Schedules != nil {
			settings.Schedules = *patch.Schedules
			settings.Schedules.Fingerprint.Protocols = slices.Clone(patch.Schedules.Fingerprint.Protocols)
		}
		return nil
	})
}

func cloneSettingsConfig(settings SettingsConfig) SettingsConfig {
	settings.Schedules.Fingerprint.Protocols = slices.Clone(settings.Schedules.Fingerprint.Protocols)
	settings.ContentSafety = cloneContentSafetyConfig(settings.ContentSafety)
	// 提示词条目含大段文本，按值拷贝 slice 会被共享修改污染，必须逐条复制。
	settings.Prompts.Entries = append([]PromptEntry{}, settings.Prompts.Entries...)
	settings.Disguise.IdentityPatterns = slices.Clone(settings.Disguise.IdentityPatterns)
	return settings
}

// ValidatePromptSettings 校验通用提示词版本库：版本号非空且不重复、
// 条目数与单条内容不超上限、生效版本必须指向已存在的版本。
// 调用前应先经 NormalizePromptSettings 归一化（trim + 刷新 UpdatedAt），
// 本函数只做拒绝性校验，不修改入参。
func ValidatePromptSettings(prompts PromptSettings) error {
	if len(prompts.Entries) > maxPromptEntries {
		return proxyConfigErrorf("通用提示词最多 %d 个版本，当前 %d 个", maxPromptEntries, len(prompts.Entries))
	}
	seen := make(map[string]struct{}, len(prompts.Entries))
	for _, entry := range prompts.Entries {
		version := strings.TrimSpace(entry.Version)
		if version == "" {
			return proxyConfigErrorf("通用提示词版本号不能为空")
		}
		if utf8.RuneCountInString(version) > maxPromptVersionLen {
			return proxyConfigErrorf("通用提示词版本号 %q 不能超过 %d 个字符", version, maxPromptVersionLen)
		}
		if utf8.RuneCountInString(entry.Note) > maxPromptNoteLen {
			return proxyConfigErrorf("通用提示词 %q 的备注不能超过 %d 个字符", version, maxPromptNoteLen)
		}
		if len(entry.Content) > maxPromptContentByte {
			return proxyConfigErrorf("通用提示词 %q 的内容不能超过 1 MiB", version)
		}
		if _, exists := seen[version]; exists {
			return proxyConfigErrorf("通用提示词版本号 %q 重复", version)
		}
		seen[version] = struct{}{}
	}
	if active := strings.TrimSpace(prompts.ActiveVersion); active != "" {
		if _, exists := seen[active]; !exists {
			return proxyConfigErrorf("生效版本 %q 不存在，请先创建该版本或清空生效版本", active)
		}
	}
	return nil
}

// NormalizePromptSettings 归一化通用提示词版本库：trim 版本号与备注、
// 刷新 UpdatedAt。内容（Content）原样保留（包括空内容——空版本允许保存，
// 作为占位草稿）。previous 为保存前的旧版本库：版本号、备注与内容均未变化的
// 条目保留旧 UpdatedAt，避免无关保存把全部条目时间戳刷成"刚改过"。
// 返回新切片，不修改入参。
func NormalizePromptSettings(prompts, previous PromptSettings) PromptSettings {
	normalized := PromptSettings{
		Entries:       make([]PromptEntry, 0, len(prompts.Entries)),
		ActiveVersion: strings.TrimSpace(prompts.ActiveVersion),
	}
	for _, entry := range prompts.Entries {
		entry.Version = strings.TrimSpace(entry.Version)
		entry.Note = strings.TrimSpace(entry.Note)
		entry.UpdatedAt = time.Now().UnixMilli()
		for _, old := range previous.Entries {
			if old.Version == entry.Version && old.Note == entry.Note && old.Content == entry.Content {
				entry.UpdatedAt = old.UpdatedAt
				break
			}
		}
		normalized.Entries = append(normalized.Entries, entry)
	}
	return normalized
}
