package scheduler

import (
	"fmt"
	"log"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/metrics"
)

type ChannelInfo struct {
	Index    int
	Name     string
	Priority int
	Status   string
	Promoted bool // 促销仅临时调整所在分组的顺序，健康检查与熔断准入照常执行

	// upstream 指向已发布不可变配置快照中的元素，筛选阶段只读；
	// 确定选中返回 SelectionResult 时再执行 Clone()，避免遍历阶段全量深拷贝。
	upstream *config.UpstreamConfig
}

// buildChannelInfosFromSlots 将已按 (Priority, Index) 排好序的不可变快照槽位转为本轮候选列表。
// 当分组内存在促销渠道时，以 O(N) 稳定扫描把促销渠道置前，避免通用 sort.Slice 开销。
func buildChannelInfosFromSlots(slots []config.ChannelSlot) ([]ChannelInfo, bool) {
	if len(slots) == 0 {
		return nil, false
	}
	hasPromoted := false
	for i := range slots {
		if config.IsChannelInPromotion(slots[i].Upstream) {
			hasPromoted = true
			break
		}
	}
	channels := make([]ChannelInfo, 0, len(slots))
	if !hasPromoted {
		for i := range slots {
			slot := &slots[i]
			channels = append(channels, ChannelInfo{
				Index:    slot.Index,
				Name:     slot.Name,
				Priority: slot.Priority,
				Status:   slot.Status,
				upstream: slot.Upstream,
			})
		}
		return channels, false
	}
	// 先放促销渠道、再放普通渠道；slots 原序已满足 (Priority, Index) 升序，稳定分区即最终顺序。
	for i := range slots {
		slot := &slots[i]
		if config.IsChannelInPromotion(slot.Upstream) {
			channels = append(channels, ChannelInfo{
				Index:    slot.Index,
				Name:     slot.Name,
				Priority: slot.Priority,
				Status:   slot.Status,
				Promoted: true,
				upstream: slot.Upstream,
			})
		}
	}
	for i := range slots {
		slot := &slots[i]
		if !config.IsChannelInPromotion(slot.Upstream) {
			channels = append(channels, ChannelInfo{
				Index:    slot.Index,
				Name:     slot.Name,
				Priority: slot.Priority,
				Status:   slot.Status,
				upstream: slot.Upstream,
			})
		}
	}
	return channels, true
}

// getActiveChannels 获取故障转移序列（按促销与配置优先级排序）。
func (s *ChannelScheduler) getActiveChannels(kind ChannelKind, poolIDs ...string) []ChannelInfo {
	if len(poolIDs) == 0 {
		slots, err := s.configManager.GetSchedulableChannels(string(kind), "")
		if err != nil {
			log.Printf("[Scheduler-Config] 读取渠道配置失败: %v", err)
			return nil
		}
		channels, _ := buildChannelInfosFromSlots(slots)
		return channels
	}
	var activeChannels []ChannelInfo
	for _, poolID := range poolIDs {
		slots, err := s.configManager.GetSchedulableChannels(string(kind), poolID)
		if err != nil {
			log.Printf("[Scheduler-Config] 读取渠道配置失败: %v", err)
			return nil
		}
		channels, _ := buildChannelInfosFromSlots(slots)
		activeChannels = append(activeChannels, channels...)
	}
	return activeChannels
}

// getUpstreamByIndex 仅深拷贝命中的单个渠道，避免克隆完整配置列表。
func (s *ChannelScheduler) getUpstreamByIndex(index int, kind ChannelKind) *config.UpstreamConfig {
	upstream, err := s.configManager.GetChannelAtIndex(string(kind), index)
	if err != nil {
		log.Printf("[Scheduler-Config] 读取渠道配置失败: %v", err)
		return nil
	}
	return upstream
}

func (s *ChannelScheduler) GetActiveChannelCount(kind ChannelKind) int {
	slots, err := s.configManager.GetSchedulableChannels(string(kind), "")
	if err != nil {
		return 0
	}
	return len(slots)
}

// GetActiveChannelCountForModel 返回指定模型可参与故障转移的渠道数，
// 包括命中分组及其后的兜底分组。
func (s *ChannelScheduler) GetActiveChannelCountForModel(kind ChannelKind, model string) int {
	_, poolSlots, err := s.configManager.SelectSchedulablePools(string(kind), model, "")
	if err != nil {
		return 0
	}
	count := 0
	for _, slots := range poolSlots {
		count += len(slots)
	}
	return count
}

// IsMultiChannelMode 判断是否为多渠道模式
func (s *ChannelScheduler) IsMultiChannelMode(kind ChannelKind) bool {
	return s.GetActiveChannelCount(kind) > 1
}

// InitializeProfiles 在启动装配时校验所有渠道的指标依赖，并同步已有画像。
func (s *ChannelScheduler) InitializeProfiles() error {
	pm := s.GetProfileManager()
	if s.configManager == nil || pm == nil {
		return fmt.Errorf("初始化性能画像缺少配置或画像管理器")
	}
	pm.SetIdentityValidator(func(identity metrics.ProfileIdentity, baseURL, credentials string) bool {
		located, ok := s.configManager.FindChannelByID(identity.ID)
		return ok && located.Kind == identity.Kind && located.Upstream.Status != config.ChannelStatusDeleted &&
			slices.Contains(located.Upstream.GetAllBaseURLs(), baseURL) && metrics.ProfileCredentials(located.Upstream.APIKeys) == credentials
	})
	for _, kind := range ChannelKinds() {
		mm := s.metricsManagers[kind]
		if mm == nil {
			return fmt.Errorf("初始化性能画像缺少 %s 指标管理器", kind)
		}
		upstreams, _, err := s.configManager.GetChannelConfig(string(kind))
		if err != nil {
			return err
		}
		syncUpstreamProfiles(mm, pm, upstreams, string(kind))
	}
	return nil
}

func syncUpstreamProfiles(mm *metrics.MetricsManager, pm *metrics.ProfileManager, upstreams []config.UpstreamConfig, kind string) {
	for channelIdx := range upstreams {
		upstream := &upstreams[channelIdx]
		if len(upstream.APIKeys) == 0 {
			continue
		}
		models := make(map[string]struct{})
		if model := strings.TrimSpace(upstream.DefaultModel); model != "" {
			models[model] = struct{}{}
		}
		for sourceModel, targetModels := range upstream.ModelMapping {
			if source := strings.TrimSpace(sourceModel); source != "" && source != "*" {
				models[source] = struct{}{}
			}
			for _, targetModel := range targetModels {
				if target := strings.TrimSpace(targetModel); target != "" {
					models[target] = struct{}{}
				}
			}
		}
		for _, baseURL := range upstream.GetAllBaseURLs() {
			for model := range models {
				mm.SyncToProfile(pm, baseURL, upstream.APIKeys, model, metrics.ProfileIdentity{Kind: kind, ID: upstream.ID, Index: channelIdx})
			}
		}
	}
}
