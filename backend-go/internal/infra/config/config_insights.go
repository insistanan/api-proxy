package config

import (
	"encoding/json"
	"fmt"
	"strings"
)

// InsightsSettings 是对话复盘与群聊的持久化设置。
// 两项功能共用本地素材库，启用后才将对应会话内容发送给模型。
type InsightsSettings struct {
	Review    InsightsReviewSettings    `json:"review"`
	GroupChat InsightsGroupChatSettings `json:"groupChat"`
}

// InsightsReviewSettings 控制自动复盘与复盘模型覆盖。
type InsightsReviewSettings struct {
	AutoEnabled bool `json:"autoEnabled"`
	// Model 为空时按会话的主力模型复盘；非空时覆盖所有复盘调用。
	Model string `json:"model"`
}

// InsightsGroupChatSettings 控制群聊总开关、定时发言与调用预算。
type InsightsGroupChatSettings struct {
	Enabled         bool `json:"enabled"`
	TimedSpeech     bool `json:"timedSpeech"`
	IntervalMinutes int  `json:"intervalMinutes"`
	DailyCallLimit  int  `json:"dailyCallLimit"`
}

// DefaultInsightsSettings 返回开箱默认值：两项功能都关闭，避免在用户不知情时上传会话内容。
func DefaultInsightsSettings() InsightsSettings {
	return InsightsSettings{
		Review: InsightsReviewSettings{AutoEnabled: false},
		GroupChat: InsightsGroupChatSettings{
			Enabled:         false,
			TimedSpeech:     true,
			IntervalMinutes: 30,
			DailyCallLimit:  60,
		},
	}
}

// NormalizeInsightsSettings 只统一空白，不猜测用户意图。
func NormalizeInsightsSettings(settings InsightsSettings) InsightsSettings {
	settings.Review.Model = strings.TrimSpace(settings.Review.Model)
	return settings
}

// UnmarshalJSON 拒绝未知字段与 null 分组，避免拼错开关后误以为已经保存。
func (settings *InsightsSettings) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("对话复盘设置必须是 JSON 对象")
	}
	for _, name := range []string{"review", "groupChat"} {
		if raw, exists := fields[name]; exists && strings.TrimSpace(string(raw)) == "null" {
			return fmt.Errorf("%s 设置不能为 null", name)
		}
	}
	type plain InsightsSettings
	return decodeStrictConfigJSON(data, (*plain)(settings))
}

// applyInsightsDefaults 只为磁盘配置缺失的字段补默认值；显式的 false 和 0 保留给校验器。
func applyInsightsDefaults(settings *InsightsSettings, raw json.RawMessage) (bool, error) {
	previous := *settings
	next := DefaultInsightsSettings()
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &next); err != nil {
			return false, fmt.Errorf("解析对话复盘配置失败: %w", err)
		}
	}
	*settings = NormalizeInsightsSettings(next)
	return len(raw) == 0 || *settings != previous, nil
}

// ValidateInsightsSettings 拒绝越界值，避免后台 ticker 以异常间隔空转或突破调用预算。
func ValidateInsightsSettings(settings InsightsSettings) error {
	chat := settings.GroupChat
	if chat.IntervalMinutes < 5 || chat.IntervalMinutes > 1440 {
		return fmt.Errorf("群聊发言间隔必须为 5–1440 分钟")
	}
	if chat.DailyCallLimit < 1 || chat.DailyCallLimit > 1000 {
		return fmt.Errorf("群聊每日调用上限必须为 1–1000 次")
	}
	return nil
}

// GetInsightsSettings 返回深拷贝后的设置快照。
func (cm *ConfigManager) GetInsightsSettings() InsightsSettings {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.config.Insights
}

// UpdateInsightsSettings 原子替换设置分组；与渠道配置共用同一次保存事务。
func (cm *ConfigManager) UpdateInsightsSettings(settings InsightsSettings) error {
	settings = NormalizeInsightsSettings(settings)
	if err := ValidateInsightsSettings(settings); err != nil {
		return proxyConfigErrorf("对话复盘配置无效: %v", err)
	}
	cm.mu.Lock()
	defer cm.mu.Unlock()
	candidate := cloneConfig(cm.config)
	candidate.Insights = settings
	return cm.saveConfigLocked(candidate)
}
