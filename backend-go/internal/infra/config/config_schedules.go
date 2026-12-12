package config

import (
	"encoding/json"
	"fmt"
	"reflect"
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
	DisguiseAutoUpdate  bool                     `json:"disguiseAutoUpdate"`
	CacheKeepalives     []CacheKeepaliveSchedule `json:"cacheKeepalives"`
}

func DefaultScheduleSettings() ScheduleSettings {
	return ScheduleSettings{
		Fingerprint:       FingerprintSchedule{Enabled: true, IntervalMinutes: 120, TopN: 3, Protocols: []string{"messages", "responses", "gemini", "chat"}},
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
	return decodeStrictConfigJSON(data, (*plain)(s))
}

func (s *ScheduleConfig) UnmarshalJSON(data []byte) error {
	// 嵌入类型的 UnmarshalJSON 不能接管整个配置对象。
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("定时配置必须是 JSON 对象")
	}
	for key, target := range map[string]any{
		"chatEnabled": &s.ChatEnabled, "chatTimedSpeech": &s.ChatTimedSpeech, "chatIntervalMinutes": &s.ChatIntervalMinutes,
		"reviewAutoEnabled": &s.ReviewAutoEnabled, "disguiseAutoUpdate": &s.DisguiseAutoUpdate,
	} {
		raw, ok := fields[key]
		if !ok || string(raw) == "null" {
			return fmt.Errorf("缺少定时配置字段 %s", key)
		}
		if err := json.Unmarshal(raw, target); err != nil {
			return err
		}
		delete(fields, key)
	}
	keepalives, ok := fields["cacheKeepalives"]
	if !ok || string(keepalives) == "null" {
		return fmt.Errorf("缺少定时配置字段 cacheKeepalives")
	}
	if err := json.Unmarshal(keepalives, &s.CacheKeepalives); err != nil {
		return err
	}
	delete(fields, "cacheKeepalives")
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, &s.ScheduleSettings)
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
		if !slices.Contains([]string{"messages", "responses", "gemini", "chat"}, protocol) || seen[protocol] {
			return proxyConfigErrorf("指纹检测协议无效或重复")
		}
		seen[protocol] = true
	}
	if s.Fingerprint.Enabled && len(seen) == 0 {
		return proxyConfigErrorf("请至少选择一个指纹检测协议")
	}
	return nil
}

func applyScheduleDefaults(candidate *Config, raw json.RawMessage) (bool, error) {
	next := DefaultScheduleSettings()
	if len(raw) != 0 {
		if string(raw) == "null" {
			return false, fmt.Errorf("定时配置不能为 null")
		}
		defaults, err := json.Marshal(next)
		if err != nil {
			return false, err
		}
		var merged, fields map[string]json.RawMessage
		if err := json.Unmarshal(defaults, &merged); err != nil {
			return false, err
		}
		if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
			return false, fmt.Errorf("定时配置必须是 JSON 对象")
		}
		if fingerprint, ok := fields["fingerprint"]; ok {
			var current, override map[string]json.RawMessage
			if err := json.Unmarshal(merged["fingerprint"], &current); err != nil {
				return false, err
			}
			if err := json.Unmarshal(fingerprint, &override); err != nil || override == nil {
				return false, fmt.Errorf("指纹检测定时配置必须是 JSON 对象")
			}
			for key, value := range override {
				current[key] = value
			}
			merged["fingerprint"], err = json.Marshal(current)
			if err != nil {
				return false, err
			}
			delete(fields, "fingerprint")
		}
		for key, value := range fields {
			merged[key] = value
		}
		data, err := json.Marshal(merged)
		if err != nil {
			return false, err
		}
		if err := json.Unmarshal(data, &next); err != nil {
			return false, fmt.Errorf("解析定时配置失败: %w", err)
		}
	}
	changed := !reflect.DeepEqual(candidate.Settings.Schedules, next)
	candidate.Settings.Schedules = next
	return changed, nil
}

func (cm *ConfigManager) GetScheduleSettings() ScheduleSettings {
	s := cm.readSnapshot().config.Settings.Schedules
	s.Fingerprint.Protocols = slices.Clone(s.Fingerprint.Protocols)
	return s
}

func (cm *ConfigManager) GetScheduleConfig() ScheduleConfig {
	c := cm.readSnapshot().config
	s := c.Settings.Schedules
	s.Fingerprint.Protocols = slices.Clone(s.Fingerprint.Protocols)
	keepalives := make([]CacheKeepaliveSchedule, 0)
	for _, set := range c.channelSets() {
		for _, upstream := range *set.upstreams {
			keepalive := upstream.CacheKeepalive
			if upstream.BuiltinProvider != "" || GetChannelStatus(&upstream) == ChannelStatusDeleted ||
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
		DisguiseAutoUpdate: c.Settings.Disguise.AutoUpdateFromRegistry, CacheKeepalives: keepalives,
	}
}

func (cm *ConfigManager) UpdateScheduleConfig(s ScheduleConfig) error {
	return cm.mutateConfig(func(c *Config) error {
		seen := make(map[string]struct{}, len(s.CacheKeepalives))
		for _, schedule := range s.CacheKeepalives {
			if schedule.Protocol != "messages" && schedule.Protocol != "responses" && schedule.Protocol != "chat" && schedule.Protocol != "gemini" {
				return proxyConfigErrorf("缓存保活协议无效")
			}
			if schedule.ChannelID == "" {
				return proxyConfigErrorf("缓存保活渠道 ID 不能为空")
			}
			key := schedule.Protocol + ":" + schedule.ChannelID
			if _, exists := seen[key]; exists {
				return proxyConfigErrorf("缓存保活渠道重复")
			}
			seen[key] = struct{}{}
			// 删除或关闭都表示不再配置自动保活，同时清空暂停标记和旧参数。
			remove := schedule.Deleted || !schedule.Enabled
			if !remove {
				if schedule.IntervalSeconds < 180 || schedule.IntervalSeconds > 3540 {
					return proxyConfigErrorf("缓存保活间隔必须为 180–3540 秒")
				}
				if schedule.MaxAttempts < 0 || schedule.MaxAttempts > 10000 || schedule.MaxIdleMinutes < 0 || schedule.MaxIdleMinutes > 1440 {
					return proxyConfigErrorf("缓存保活次数须为 0–10000，持续时间须为 0–1440 分钟")
				}
			}
			found := false
			for _, set := range c.channelSets() {
				if set.kind != schedule.Protocol {
					continue
				}
				for index := range *set.upstreams {
					upstream := &(*set.upstreams)[index]
					if upstream.ID != schedule.ChannelID {
						continue
					}
					if upstream.BuiltinProvider != "" || !SupportsCacheKeepalive(set.kind, upstream.ServiceType) {
						return proxyConfigErrorf("该渠道不支持缓存保活")
					}
					if remove {
						upstream.CacheKeepalive = CacheKeepaliveConfig{}
						upstream.CacheKeepalivePaused = false
					} else {
						upstream.CacheKeepalive.Enabled = schedule.Enabled
						upstream.CacheKeepalive.IntervalSeconds = schedule.IntervalSeconds
						upstream.CacheKeepalive.MaxAttempts = schedule.MaxAttempts
						upstream.CacheKeepalive.MaxIdleMinutes = schedule.MaxIdleMinutes
						upstream.CacheKeepalivePaused = schedule.Paused
					}
					found = true
					break
				}
			}
			if !found {
				return proxyConfigErrorf("缓存保活渠道不存在，请刷新定时配置")
			}
		}
		c.Settings.Schedules = s.ScheduleSettings
		c.Settings.Schedules.Fingerprint.Protocols = slices.Clone(s.Fingerprint.Protocols)
		c.Insights.GroupChat.Enabled = s.ChatEnabled
		c.Insights.GroupChat.TimedSpeech = s.ChatTimedSpeech
		c.Insights.GroupChat.IntervalMinutes = s.ChatIntervalMinutes
		c.Insights.Review.AutoEnabled = s.ReviewAutoEnabled
		c.Settings.Disguise.AutoUpdateFromRegistry = s.DisguiseAutoUpdate
		return nil
	})
}
