package config

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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
