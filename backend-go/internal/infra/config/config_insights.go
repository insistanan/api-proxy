package config

import (
	"fmt"
	"strings"
)

// InsightsSettings 是对话复盘与群聊的持久化设置。
// 两项功能共用本地素材库，启用后才将对应会话内容发送给模型。
type InsightsSettings struct {
	// FallbackProtocol 仅供无唯一来源的任务使用；留空时必须报错，不跨池试探。
	FallbackProtocol string                    `json:"fallbackProtocol"`
	Review           InsightsReviewSettings    `json:"review"`
	GroupChat        InsightsGroupChatSettings `json:"groupChat"`
}

// InsightsReviewSettings 控制自动复盘与用户画像模型。
type InsightsReviewSettings struct {
	AutoEnabled bool `json:"autoEnabled"`
	// Model 指定用户画像模型；会话复盘使用会话自身模型。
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
			DailyCallLimit:  100,
		},
	}
}

// NormalizeInsightsSettings 只统一空白，不猜测用户意图。
func NormalizeInsightsSettings(settings InsightsSettings) InsightsSettings {
	settings.Review.Model = strings.TrimSpace(settings.Review.Model)
	settings.FallbackProtocol = strings.TrimSpace(settings.FallbackProtocol)
	return settings
}

// UnmarshalJSON 拒绝未知字段与 null 分组，避免拼错开关后误以为已经保存。
func (settings *InsightsSettings) UnmarshalJSON(data []byte) error {
	input := struct {
		FallbackProtocol string                     `json:"fallbackProtocol"`
		Review           *InsightsReviewSettings    `json:"review"`
		GroupChat        *InsightsGroupChatSettings `json:"groupChat"`
	}{settings.FallbackProtocol, new(settings.Review), new(settings.GroupChat)}
	if err := decodeStrictConfigJSON(data, &input); err != nil {
		return err
	}
	if input.Review == nil || input.GroupChat == nil {
		return fmt.Errorf("对话复盘设置分组不能为 null")
	}
	*settings = InsightsSettings{FallbackProtocol: input.FallbackProtocol, Review: *input.Review, GroupChat: *input.GroupChat}
	return nil
}

// ValidateInsightsSettings 拒绝越界值，避免后台 ticker 以异常间隔空转或突破调用预算。
func ValidateInsightsSettings(settings InsightsSettings) error {
	if settings.FallbackProtocol != "" && !IsConversationChannelKind(settings.FallbackProtocol) {
		return fmt.Errorf("无来源任务入口协议必须为 messages、responses、chat 或 gemini")
	}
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
	snapshot := cm.readSnapshot()
	return snapshot.config.Insights
}

// UpdateInsightsSettings 原子替换设置分组；与渠道配置共用同一次保存事务。
func (cm *ConfigManager) UpdateInsightsSettings(settings InsightsSettings) error {
	return cm.mutateConfig(func(candidate *Config) error {
		candidate.Insights = NormalizeInsightsSettings(settings)
		return nil
	})
}
