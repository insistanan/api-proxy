package config

import (
	"fmt"
	"log"
	"slices"
	"time"

	"insistanan/api-proxy/internal/protocol/codec"
)

// GetNextAPIKey 获取下一个 API 密钥（纯 failover 模式）
// apiType: 接口类型（Messages/Responses/Gemini），用于日志标签前缀
func (cm *ConfigManager) GetNextAPIKey(upstream *UpstreamConfig, failedKeys map[string]bool, apiType string) (string, error) {
	if len(upstream.APIKeys) == 0 {
		return "", fmt.Errorf("上游 %s 没有可用的API密钥", upstream.Name)
	}
	cm.failedMu.RLock()
	defer cm.failedMu.RUnlock()
	now := time.Now()
	oldestTime := now
	oldestKey := ""
	hasOldest := false
	for index, key := range upstream.APIKeys {
		if slices.Contains(upstream.DisabledAPIKeys, key) || failedKeys[key] {
			continue
		}
		failure := cm.failedKeysCache[upstream.RequestIdentity(key).Fingerprint()]
		if failure == nil || now.Sub(failure.Timestamp) >= cm.failureRecoveryTime(failure) {
			log.Printf("[%s-Key] 故障转移选择密钥 %s (%d/%d)", apiType, codec.MaskAPIKey(key), index+1, len(upstream.APIKeys))
			return key, nil
		}
		if !hasOldest || failure.Timestamp.Before(oldestTime) {
			oldestTime, oldestKey = failure.Timestamp, key
			hasOldest = true
		}
	}
	if !hasOldest {
		return "", fmt.Errorf("上游 %s 的所有API密钥都暂时不可用", upstream.Name)
	}
	log.Printf("[%s-Key] 警告: 所有密钥都失效，尝试最早失败的密钥: %s", apiType, codec.MaskAPIKey(oldestKey))
	return oldestKey, nil
}

// MarkKeyAsFailed 标记密钥失败
// apiType: 接口类型（Messages/Responses/Gemini），用于日志标签前缀
func (cm *ConfigManager) MarkKeyAsFailed(upstream *UpstreamConfig, apiKey string, apiType string) {
	cm.failedMu.Lock()
	defer cm.failedMu.Unlock()
	identity := upstream.RequestIdentity(apiKey).Fingerprint()
	if cm.failedKeysCache == nil {
		cm.failedKeysCache = make(map[string]*FailedKey)
	}
	if failure, exists := cm.failedKeysCache[identity]; exists {
		failure.FailureCount++
		failure.Timestamp = time.Now()
	} else {
		cm.failedKeysCache[identity] = &FailedKey{
			Timestamp:    time.Now(),
			FailureCount: 1,
		}
	}

	failure := cm.failedKeysCache[identity]
	log.Printf("[%s-Key] 标记API密钥失败: %s (失败次数: %d, 恢复时间: %v)",
		apiType, codec.MaskAPIKey(apiKey), failure.FailureCount, cm.failureRecoveryTime(failure))
}

// failureRecoveryTime 在持有 failedMu 时读取失败次数对应的冷却窗口。
func (cm *ConfigManager) failureRecoveryTime(failure *FailedKey) time.Duration {
	if failure.FailureCount > cm.maxFailureCount {
		return cm.keyRecoveryTime * 2
	}
	return cm.keyRecoveryTime
}

// 删除渠道后只清理无引用身份；多个渠道指向同一真实上游时共享故障记录。
func (cm *ConfigManager) pruneFailedKeysLocked() {
	cm.failedMu.Lock()
	defer cm.failedMu.Unlock()
	active := make(map[string]bool)
	for _, set := range cm.config.channelSets() {
		for _, upstream := range *set.upstreams {
			if GetChannelStatus(&upstream) == ChannelStatusDeleted {
				continue
			}
			for _, baseURL := range upstream.GetAllBaseURLs() {
				for _, key := range upstream.APIKeys {
					active[upstreamIdentity(&upstream, baseURL, key).Fingerprint()] = true
				}
			}
		}
	}
	for identity := range cm.failedKeysCache {
		if !active[identity] {
			delete(cm.failedKeysCache, identity)
		}
	}
}

// cleanupExpiredFailures 清理过期的失败记录
func (cm *ConfigManager) cleanupExpiredFailures() {
	defer cm.workers.Done()
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-cm.stopChan:
			return
		case <-ticker.C:
			cm.failedMu.Lock()
			now := time.Now()
			for key, failure := range cm.failedKeysCache {
				if now.Sub(failure.Timestamp) > cm.failureRecoveryTime(failure) {
					delete(cm.failedKeysCache, key)
					log.Printf("[Config-Key] 上游身份 %s 已从失败列表中恢复", key[:12])
				}
			}
			cm.failedMu.Unlock()
		}
	}
}
