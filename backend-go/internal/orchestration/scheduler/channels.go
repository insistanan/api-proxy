package scheduler

import (
	"log"

	"insistanan/api-proxy/internal/infra/config"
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

func (s *ChannelScheduler) getChannelPools(kind ChannelKind) []config.ChannelPool {
	return s.configManager.GetChannelPools(string(kind))
}

// getUpstreamByIndex 仅深拷贝命中的单个渠道，避免克隆完整配置列表。
func (s *ChannelScheduler) getUpstreamByIndex(index int, kind ChannelKind) *config.UpstreamConfig {
	upstream, err := s.configManager.GetChannelCopyByIndex(string(kind), index)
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
