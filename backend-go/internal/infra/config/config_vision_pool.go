package config

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"
)

// conversationChannelKinds 是共享图片理解池覆盖的会话协议，顺序固定，
// 用于跨协议查找与前端展示的稳定排序。
var conversationChannelKinds = []string{"messages", "responses", "gemini", "chat"}

// ConversationChannelKinds 返回共享图片理解池覆盖的会话协议（只读副本）。
func ConversationChannelKinds() []string {
	return append([]string(nil), conversationChannelKinds...)
}

// IsConversationChannelKind 判断 kind 是否属于共享图片理解池覆盖的会话协议。
func IsConversationChannelKind(kind string) bool {
	return slices.Contains(conversationChannelKinds, kind)
}

// publicPoolChannels 在同一快照内枚举公共池成员；看板可跳过已取得本地指标的协议。
func (cm *ConfigManager) publicPoolChannels(skipKind string) []LocatedChannel {
	snapshot := cm.readSnapshot()
	result := make([]LocatedChannel, 0)
	for _, set := range snapshot.config.channelSets() {
		kind := set.kind
		if kind == skipKind || !IsConversationChannelKind(kind) {
			continue
		}
		upstreams := *set.upstreams
		for index := range upstreams {
			upstream := &upstreams[index]
			if upstream.Status == ChannelStatusDeleted {
				continue
			}
			if !upstream.ExcludeFromConversation || !upstream.VisionCapable {
				continue
			}
			result = append(result, LocatedChannel{Kind: kind, Index: index, Upstream: *upstream.Clone()})
		}
	}
	return result
}

// PublicVisionChannels 返回跨四个会话协议的共享公用图片理解渠道快照。
func (cm *ConfigManager) PublicVisionChannels() []LocatedChannel {
	return cm.publicPoolChannels("")
}

// OtherPublicPoolChannels 返回其他协议的公用图片理解渠道。
func (cm *ConfigManager) OtherPublicPoolChannels(kind string) []LocatedChannel {
	return cm.publicPoolChannels(kind)
}

// VisionLayerDependent 只包含确认删除所需的渠道身份，不暴露上游地址或密钥。
type VisionLayerDependent struct {
	Feature  string `json:"feature,omitempty"`
	Blocking bool   `json:"blocking,omitempty"`
	Kind     string `json:"kind"`
	Index    int    `json:"index"`
	Name     string `json:"name"`
}

type ChannelDeletionImpact struct {
	ChannelID    string                 `json:"channelId,omitempty"`
	Name         string                 `json:"name"`
	ChannelCount int                    `json:"channelCount"`
	Dependents   []VisionLayerDependent `json:"dependents"`
}

func (cfg *Config) visionLayerDependents(targetIDs map[string]struct{}) []VisionLayerDependent {
	result := make([]VisionLayerDependent, 0)
	for _, set := range cfg.channelSets() {
		upstreams := *set.upstreams
		for index := range upstreams {
			owner := &upstreams[index]
			if owner.Status == ChannelStatusDeleted {
				continue
			}
			if _, deleting := targetIDs[owner.ID]; deleting {
				continue
			}
			if _, referenced := targetIDs[strings.TrimSpace(owner.VisionLayerChannelID)]; referenced {
				result = append(result, VisionLayerDependent{Kind: set.kind, Index: index, Name: owner.Name})
			}
		}
	}
	return result
}

// detachVisionLayers 仅修改候选快照，与渠道删除一同提交，失败时不改变现有配置。
func (cfg *Config) detachVisionLayers(targetIDs map[string]struct{}) {
	dependents := cfg.visionLayerDependents(targetIDs)
	for _, set := range cfg.channelSets() {
		for _, dependent := range dependents {
			if dependent.Kind != set.kind {
				continue
			}
			disableVisionLayer(&(*set.upstreams)[dependent.Index])
		}
	}
}

func disableVisionLayer(owner *UpstreamConfig) {
	owner.VisionCapable = false
	owner.VisionLayerEnabled = false
	owner.VisionLayerChannelID = ""
	owner.VisionLayerModel = ""
}

// GetChannelDeletionImpact 预览单渠道或分组删除的影响；真正删除时重新按最新快照解除引用。
func (cm *ConfigManager) GetChannelDeletionImpact(kind string, channelIndex *int, poolID string) (ChannelDeletionImpact, error) {
	snapshot := cm.readSnapshot()
	impact := ChannelDeletionImpact{}
	cs, err := snapshot.config.channelSetFor(kind)
	if err != nil {
		return impact, err
	}
	targetIDs := make(map[string]struct{})
	if channelIndex != nil {
		if poolID != "" || *channelIndex < 0 || *channelIndex >= len(*cs.upstreams) {
			return impact, fmt.Errorf("无效的渠道删除目标")
		}
		channel := (*cs.upstreams)[*channelIndex]
		if channel.Status == ChannelStatusDeleted {
			return impact, fmt.Errorf("渠道已删除")
		}
		if err := rejectBuiltinChannel(*cs.upstreams, *channelIndex); err != nil {
			return impact, err
		}
		impact.Name, impact.ChannelCount = channel.Name, 1
		impact.ChannelID = channel.ID
		if channel.ID != "" {
			targetIDs[channel.ID] = struct{}{}
		}
	} else {
		if poolID == DefaultChannelPoolID || poolID == FreeChannelPoolID {
			return impact, fmt.Errorf("内置分组不能删除")
		}
		for _, pool := range *cs.pools {
			if pool.ID == poolID {
				impact.Name = pool.Name
				break
			}
		}
		if impact.Name == "" {
			return impact, fmt.Errorf("分组不存在")
		}
		for _, channel := range *cs.upstreams {
			if channel.PoolID == poolID && channel.Status != ChannelStatusDeleted {
				impact.ChannelCount++
				if channel.ID != "" {
					targetIDs[channel.ID] = struct{}{}
				}
			}
		}
	}
	impact.Dependents = snapshot.config.visionLayerDependents(targetIDs)
	impact.Dependents = append(impact.Dependents, snapshot.config.blockingChannelDependents(targetIDs)...)
	return impact, nil
}

func (cm *ConfigManager) DuplicateChannel(kind string, index int) error {
	return cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		if err := rejectBuiltinChannel(*cs.upstreams, index); err != nil {
			return err
		}
		var err error
		*cs.upstreams, err = insertClonedUpstream(*cs.upstreams, index, time.Now())
		return err
	})
}

func (cm *ConfigManager) TidyProblemChannels(kind string) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate := cloneConfig(cm.config)
	cs, err := candidate.channelSetFor(kind)
	if err != nil {
		return err
	}
	if !reorderProblemChannelsStable(*cs.upstreams) {
		return nil
	}
	return cm.saveConfigLocked(candidate)
}

func (cm *ConfigManager) startChannelLifecycleWorker() {
	defer cm.workers.Done()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	lastLifecycle := time.Now()
	lastDeprecatedCleanup := time.Now()
	for {
		select {
		case <-ticker.C:
			now := time.Now()
			schedule := cm.GetScheduleSettings()
			if now.Sub(lastLifecycle) < time.Duration(schedule.ChannelLifecycleMinutes)*time.Minute {
				continue
			}
			cleanupDeprecated := now.Sub(lastDeprecatedCleanup) >= time.Duration(schedule.DeprecatedCleanupHours)*time.Hour
			if err := cm.runChannelLifecycle(now, cleanupDeprecated); err != nil {
				log.Printf("[Config-Lifecycle] 警告: 渠道生命周期维护失败: %v", err)
			}
			lastLifecycle = now
			if cleanupDeprecated {
				lastDeprecatedCleanup = now
			}
		case <-cm.stopChan:
			return
		}
	}
}

func (cm *ConfigManager) runChannelLifecycle(now time.Time, cleanupDeprecated bool) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate := cloneConfig(cm.config)
	changed := false
	var blocked []error
	for _, set := range candidate.channelSets() {
		deleted := false
		for index := range *set.upstreams {
			before := (*set.upstreams)[index]
			next, itemChanged := applyChannelLifecycle(before, now, cleanupDeprecated)
			if !itemChanged {
				continue
			}
			(*set.upstreams)[index] = next
			// 只有状态变更可能破坏渠道引用；过期时间等元数据由保存入口统一校验。
			if before.Status != next.Status {
				if err := validateLifecycleReferences(&candidate, &set); err != nil {
					(*set.upstreams)[index] = before
					blocked = append(blocked, fmt.Errorf("保留受引用约束的渠道 %s/%s: %w", set.kind, before.ID, err))
					continue
				}
			}
			if next.Status == ChannelStatusDeleted {
				deleted = true
			} else if channelStatusPool(&before) != channelStatusPool(&next) {
				moveChannelToStatusPoolTail(*set.upstreams, index)
			}
			changed = true
		}
		if deleted {
			normalizeUpstreamPriorities(*set.upstreams)
		}
	}

	if !changed {
		return errors.Join(blocked...)
	}
	if err := cm.saveConfigLocked(candidate); err != nil {
		return fmt.Errorf("保存生命周期维护结果失败: %w", err)
	}
	return errors.Join(blocked...)
}
