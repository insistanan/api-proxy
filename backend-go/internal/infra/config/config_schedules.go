package config

import (
	"fmt"
	"slices"
)

type FingerprintSchedule struct {
	Enabled         bool     `json:"enabled"`
	IntervalMinutes int      `json:"intervalMinutes"`
	TopN            int      `json:"topN"`
	Protocols       []string `json:"protocols"`
}

type ScheduleSettings struct {
	Fingerprint                  FingerprintSchedule `json:"fingerprint"`
	ExtractionMinutes            int                 `json:"extractionMinutes"`
	InsightsPollSeconds          int                 `json:"insightsPollSeconds"`
	ReviewIdleMinutes            int                 `json:"reviewIdleMinutes"`
	ChatActiveMinutes            int                 `json:"chatActiveMinutes"`
	ChatJitterPercent            int                 `json:"chatJitterPercent"`
	ChatActiveWindowMinutes      int                 `json:"chatActiveWindowMinutes"`
	ChatActiveRounds             int                 `json:"chatActiveRounds"`
	ChatAwaySpeech               bool                `json:"chatAwaySpeech"`
	DisguiseSyncMinutes          int                 `json:"disguiseSyncMinutes"`
	SkillsRepairMinutes          int                 `json:"skillsRepairMinutes"`
	SkillsCollectMinutes         int                 `json:"skillsCollectMinutes"`
	ChannelLifecycleMinutes      int                 `json:"channelLifecycleMinutes"`
	DeprecatedCleanupHours       int                 `json:"deprecatedCleanupHours"`
	ConversationCleanupMinutes   int                 `json:"conversationCleanupMinutes"`
	SessionCleanupMinutes        int                 `json:"sessionCleanupMinutes"`
	SafetyHistoryCleanupMinutes  int                 `json:"safetyHistoryCleanupMinutes"`
	SensitiveMappingCleanupHours int                 `json:"sensitiveMappingCleanupHours"`
	MetricsCleanupHours          int                 `json:"metricsCleanupHours"`
	LogCleanupMinutes            int                 `json:"logCleanupMinutes"`
	FingerprintCleanupHours      int                 `json:"fingerprintCleanupHours"`
	PerformanceScoreSeconds      int                 `json:"performanceScoreSeconds"`
	ForestSyncSeconds            int                 `json:"forestSyncSeconds"`
}

type CacheKeepaliveSchedule struct {
	Protocol        string `json:"protocol"`
	ChannelID       string `json:"channelId"`
	ChannelName     string `json:"channelName"`
	Enabled         bool   `json:"enabled"`
	Paused          bool   `json:"paused"`
	Deleted         bool   `json:"deleted,omitempty"`
	IntervalSeconds int    `json:"intervalSeconds"`
	MaxAttempts     int    `json:"maxAttempts"`
	MaxIdleMinutes  int    `json:"maxIdleMinutes"`
}

// ScheduleConfig 投影已有功能开关，仍由各自业务配置持有，避免两份设置漂移。
type ScheduleConfig struct {
	ScheduleSettings
	ChatEnabled         bool                     `json:"chatEnabled"`
	ChatTimedSpeech     bool                     `json:"chatTimedSpeech"`
	ChatIntervalMinutes int                      `json:"chatIntervalMinutes"`
	ReviewAutoEnabled   bool                     `json:"reviewAutoEnabled"`
	CacheKeepalives     []CacheKeepaliveSchedule `json:"cacheKeepalives"`
}

func DefaultScheduleSettings() ScheduleSettings {
	return ScheduleSettings{
		Fingerprint:       FingerprintSchedule{Enabled: true, IntervalMinutes: 120, TopN: 3, Protocols: ConversationChannelKinds()},
		ExtractionMinutes: 2, InsightsPollSeconds: 60, ReviewIdleMinutes: 180,
		ChatActiveMinutes: 10, ChatJitterPercent: 30, ChatActiveWindowMinutes: 120, ChatActiveRounds: 6,
		DisguiseSyncMinutes: 360, SkillsRepairMinutes: 5, SkillsCollectMinutes: 180,
		ChannelLifecycleMinutes: 60, DeprecatedCleanupHours: 12,
		ConversationCleanupMinutes: 10, SessionCleanupMinutes: 5, SafetyHistoryCleanupMinutes: 1,
		SensitiveMappingCleanupHours: 24, MetricsCleanupHours: 1,
		LogCleanupMinutes:       1,
		FingerprintCleanupHours: 1,
		PerformanceScoreSeconds: 30,
		ForestSyncSeconds:       2,
	}
}

func (s *ScheduleSettings) UnmarshalJSON(data []byte) error {
	type plain ScheduleSettings
	return decodeValueSettings(data, (*plain)(s))
}

func (s *FingerprintSchedule) UnmarshalJSON(data []byte) error {
	type plain FingerprintSchedule
	return decodeValueSettings(data, (*plain)(s))
}

// 关闭会清除整份保活配置，不能把缺失的开关当作显式关闭。
func (s *CacheKeepaliveSchedule) UnmarshalJSON(data []byte) error {
	type plain CacheKeepaliveSchedule
	var input struct {
		plain
		Enabled *bool `json:"enabled"`
		Paused  *bool `json:"paused"`
	}
	if err := decodeValueSettings(data, &input); err != nil {
		return err
	}
	if input.Enabled == nil || input.Paused == nil {
		return fmt.Errorf("缓存保活设置缺少启用或暂停状态")
	}
	*s = CacheKeepaliveSchedule(input.plain)
	s.Enabled, s.Paused = *input.Enabled, *input.Paused
	return nil
}

func (s *ScheduleConfig) UnmarshalJSON(data []byte) error {
	// 用无方法的嵌入类型一次解码整份表单；允许零值的字段须显式提交。
	type periods ScheduleSettings
	type fingerprint FingerprintSchedule
	var input struct {
		periods
		Fingerprint struct {
			fingerprint
			Enabled *bool `json:"enabled"`
		} `json:"fingerprint"`
		ChatJitterPercent   *int                     `json:"chatJitterPercent"`
		ChatAwaySpeech      *bool                    `json:"chatAwaySpeech"`
		ChatEnabled         *bool                    `json:"chatEnabled"`
		ChatTimedSpeech     *bool                    `json:"chatTimedSpeech"`
		ChatIntervalMinutes *int                     `json:"chatIntervalMinutes"`
		ReviewAutoEnabled   *bool                    `json:"reviewAutoEnabled"`
		CacheKeepalives     []CacheKeepaliveSchedule `json:"cacheKeepalives"`
	}
	if err := decodeStrictConfigJSON(data, &input); err != nil {
		return err
	}
	if input.ChatEnabled == nil || input.ChatTimedSpeech == nil || input.ChatIntervalMinutes == nil ||
		input.ChatJitterPercent == nil || input.ChatAwaySpeech == nil || input.ReviewAutoEnabled == nil || input.CacheKeepalives == nil {
		return fmt.Errorf("定时配置缺少群聊、复盘或缓存保活设置")
	}
	if input.Fingerprint.Enabled == nil || input.Fingerprint.Protocols == nil {
		return fmt.Errorf("定时配置缺少指纹检测开关或协议列表")
	}
	input.periods.Fingerprint = FingerprintSchedule(input.Fingerprint.fingerprint)
	input.periods.Fingerprint.Enabled = *input.Fingerprint.Enabled
	input.periods.ChatJitterPercent, input.periods.ChatAwaySpeech = *input.ChatJitterPercent, *input.ChatAwaySpeech
	*s = ScheduleConfig{
		ScheduleSettings: ScheduleSettings(input.periods),
		ChatEnabled:      *input.ChatEnabled, ChatTimedSpeech: *input.ChatTimedSpeech, ChatIntervalMinutes: *input.ChatIntervalMinutes,
		ReviewAutoEnabled: *input.ReviewAutoEnabled, CacheKeepalives: input.CacheKeepalives,
	}
	return nil
}

func ValidateScheduleSettings(s ScheduleSettings) error {
	for _, field := range []struct {
		name            string
		value, min, max int
	}{
		{"指纹检测间隔", s.Fingerprint.IntervalMinutes, 5, 10080}, {"指纹检测排名数量", s.Fingerprint.TopN, 1, 20},
		{"素材抽取间隔", s.ExtractionMinutes, 1, 1440}, {"洞察任务检查间隔", s.InsightsPollSeconds, 5, 3600},
		{"自动复盘等待", s.ReviewIdleMinutes, 1, 10080}, {"活跃发言间隔", s.ChatActiveMinutes, 1, 1440},
		{"发言随机浮动", s.ChatJitterPercent, 0, 90}, {"群聊活跃窗口", s.ChatActiveWindowMinutes, 1, 1440},
		{"群聊活跃轮数", s.ChatActiveRounds, 1, 100}, {"伪装版本同步间隔", s.DisguiseSyncMinutes, 5, 10080},
		{"Skills 补齐间隔", s.SkillsRepairMinutes, 1, 1440}, {"Skills 收集间隔", s.SkillsCollectMinutes, 1, 10080},
		{"渠道生命周期检查间隔", s.ChannelLifecycleMinutes, 1, 1440}, {"废弃渠道清理检查间隔", s.DeprecatedCleanupHours, 1, 168},
		{"对话观测清理间隔", s.ConversationCleanupMinutes, 1, 1440}, {"Responses 历史清理间隔", s.SessionCleanupMinutes, 1, 1440},
		{"安全审计清理间隔", s.SafetyHistoryCleanupMinutes, 1, 1440}, {"脱敏映射清理间隔", s.SensitiveMappingCleanupHours, 1, 168},
		{"指标数据清理间隔", s.MetricsCleanupHours, 1, 168},
		{"日志清理间隔", s.LogCleanupMinutes, 1, 1440},
		{"指纹任务记录清理间隔", s.FingerprintCleanupHours, 1, 168},
		{"渠道性能评分间隔", s.PerformanceScoreSeconds, 5, 600},
		{"森林成长结算间隔", s.ForestSyncSeconds, 1, 60},
	} {
		if field.value < field.min || field.value > field.max {
			return proxyConfigErrorf("%s必须为 %d–%d", field.name, field.min, field.max)
		}
	}
	seen := map[string]bool{}
	for _, protocol := range s.Fingerprint.Protocols {
		if !IsConversationChannelKind(protocol) || seen[protocol] {
			return proxyConfigErrorf("指纹检测协议无效或重复")
		}
		seen[protocol] = true
	}
	if s.Fingerprint.Enabled && len(seen) == 0 {
		return proxyConfigErrorf("请至少选择一个指纹检测协议")
	}
	return nil
}

func (cm *ConfigManager) GetScheduleSettings() ScheduleSettings {
	s := cm.readSnapshot().config.Settings.Schedules
	s.Fingerprint.Protocols = slices.Clone(s.Fingerprint.Protocols)
	return s
}

func (cm *ConfigManager) GetScheduleConfig() ScheduleConfig {
	c := cm.readSnapshot().config
	s := c.Settings.Schedules
	s.Fingerprint.Protocols = append([]string{}, s.Fingerprint.Protocols...)
	keepalives := make([]CacheKeepaliveSchedule, 0)
	for _, set := range c.channelSets() {
		for _, upstream := range *set.upstreams {
			keepalive := upstream.CacheKeepalive
			if upstream.BuiltinProvider != "" || upstream.Status == ChannelStatusDeleted ||
				!SupportsCacheKeepalive(set.kind, upstream.ServiceType) || !keepalive.Enabled {
				continue
			}
			keepalives = append(keepalives, CacheKeepaliveSchedule{
				Protocol: set.kind, ChannelID: upstream.ID, ChannelName: upstream.Name,
				Enabled: keepalive.Enabled, Paused: upstream.CacheKeepalivePaused, IntervalSeconds: keepalive.IntervalSeconds,
				MaxAttempts: keepalive.MaxAttempts, MaxIdleMinutes: keepalive.MaxIdleMinutes,
			})
		}
	}
	return ScheduleConfig{
		ScheduleSettings: s, ChatEnabled: c.Insights.GroupChat.Enabled, ChatTimedSpeech: c.Insights.GroupChat.TimedSpeech,
		ChatIntervalMinutes: c.Insights.GroupChat.IntervalMinutes, ReviewAutoEnabled: c.Insights.Review.AutoEnabled,
		CacheKeepalives: keepalives,
	}
}

func (cm *ConfigManager) UpdateScheduleConfig(s ScheduleConfig) error {
	return cm.mutateConfig(func(c *Config) error {
		seen := make(map[string]struct{}, len(s.CacheKeepalives))
		for _, schedule := range s.CacheKeepalives {
			if !IsConversationChannelKind(schedule.Protocol) {
				return proxyConfigErrorf("缓存保活协议无效")
			}
			if schedule.ChannelID == "" {
				return proxyConfigErrorf("缓存保活渠道 ID 不能为空")
			}
			if _, exists := seen[schedule.ChannelID]; exists {
				return proxyConfigErrorf("缓存保活渠道重复")
			}
			seen[schedule.ChannelID] = struct{}{}
			set, err := c.channelSetFor(schedule.Protocol)
			if err != nil {
				return err
			}
			channels := *set.upstreams
			index := findUpstreamIndexByID(channels, schedule.ChannelID)
			if index < 0 || channels[index].Status == ChannelStatusDeleted {
				return proxyConfigErrorf("缓存保活渠道不存在，请刷新定时配置")
			}
			upstream := &channels[index]
			if upstream.BuiltinProvider != "" || !SupportsCacheKeepalive(set.kind, upstream.ServiceType) {
				return proxyConfigErrorf("该渠道不支持缓存保活")
			}
			if schedule.Deleted || !schedule.Enabled {
				upstream.CacheKeepalive = CacheKeepaliveConfig{}
				upstream.CacheKeepalivePaused = false
				continue
			}
			// 仅替换定时页可编辑的字段，参数范围由 ValidateCacheKeepalive 统一校验。
			upstream.CacheKeepalive.Enabled = true
			upstream.CacheKeepalive.IntervalSeconds = schedule.IntervalSeconds
			upstream.CacheKeepalive.MaxAttempts = schedule.MaxAttempts
			upstream.CacheKeepalive.MaxIdleMinutes = schedule.MaxIdleMinutes
			upstream.CacheKeepalivePaused = schedule.Paused
		}
		c.Settings.Schedules = s.ScheduleSettings
		c.Settings.Schedules.Fingerprint.Protocols = slices.Clone(s.Fingerprint.Protocols)
		c.Insights.GroupChat.Enabled = s.ChatEnabled
		c.Insights.GroupChat.TimedSpeech = s.ChatTimedSpeech
		c.Insights.GroupChat.IntervalMinutes = s.ChatIntervalMinutes
		c.Insights.Review.AutoEnabled = s.ReviewAutoEnabled
		return nil
	})
}
