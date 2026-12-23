package config

import (
	"log"
	"slices"
)

// ConsumePromotionCount 消费促销请求次数（多 kind 共享方法）
func (cm *ConfigManager) ConsumePromotionCount(channelIndex int, channelType string) {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate := cm.config
	cs, err := candidate.channelSetFor(channelType)
	if err != nil {
		log.Printf("[Config-Promotion] 消费促销次数失败: %v", err)
		return
	}
	// 只复制促销所属列表，保持其他已发布配置共享且只读。
	list := *cs.upstreams
	if channelIndex < 0 || channelIndex >= len(list) || list[channelIndex].PromotionCount <= 0 || !IsChannelInPromotion(&list[channelIndex]) {
		return
	}
	*cs.upstreams = slices.Clone(list)
	upstream := &(*cs.upstreams)[channelIndex]
	upstream.PromotionCount--
	if upstream.PromotionCount == 0 {
		upstream.PromotionUntil = nil
		log.Printf("[Config-Promotion] %s渠道 [%d] %s 促销次数已用完，自动清除促销状态", channelType, channelIndex, upstream.Name)
	}
	cm.config = candidate
	cm.publishReadSnapshotLocked()
}

// 外部配置重载不消耗运行中的额度；稳定 ID 消失或显式设置时间促销时不再继承。
func inheritRuntimePromotions(next *Config, current Config) {
	active := make(map[string]UpstreamConfig)
	for _, set := range current.channelSets() {
		for _, channel := range *set.upstreams {
			if channel.PromotionCount > 0 && IsChannelInPromotion(&channel) {
				active[channel.ID] = channel
			}
		}
	}
	for _, set := range next.channelSets() {
		for i := range *set.upstreams {
			channel := &(*set.upstreams)[i]
			previous, ok := active[channel.ID]
			if ok && channel.PromotionUntil == nil && channel.Status != ChannelStatusDeleted {
				channel.PromotionCount = previous.PromotionCount
				channel.PromotionUntil = previous.PromotionUntil
			}
		}
	}
}
