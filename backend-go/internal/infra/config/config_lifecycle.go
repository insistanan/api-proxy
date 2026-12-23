package config

import (
	"errors"
	"fmt"
	"log"
	"time"
)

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
