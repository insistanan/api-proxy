// Key 级健康、熔断恢复、清理与画像同步。

package metrics

import (
	"log"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamreq"
)

// SetCircuitEnabledProvider 注入按入口协议读取的熔断总开关。
// 关闭时只停止“依据失败率剔除 Key/渠道”，失败统计与展示照常记录。
func (m *MetricsManager) SetCircuitEnabledProvider(provider func() bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.circuitEnabledProvider = provider
}

// circuitEnabledLocked 读取熔断开关，调用前需持有锁（任一方向）。
func (m *MetricsManager) circuitEnabledLocked() bool {
	return m.circuitEnabledProvider == nil || m.circuitEnabledProvider()
}

// IsChannelHealthyWithKeys 判断渠道是否健康（逐 Key 独立判断）
//
// 改为逐 Key 独立判断而非简单聚合：
//   - 每个 Key 独立计算失败率，有足够样本的 Key 中任一个不健康则渠道不健康
//   - 避免一个坏 Key 被其他大量健康 Key 的指标"稀释"掉
//   - 所有 Key 都样本不足时默认健康（给新渠道/新 Key 机会）
//
// activeKeys: 当前渠道配置的所有活跃 API Keys
func (m *MetricsManager) IsChannelHealthyWithKeys(baseURL string, activeKeys []string, channelIndex int) bool {
	if len(activeKeys) == 0 {
		return false
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.circuitEnabledLocked() {
		return true
	}

	minRequests := max(3, m.windowSize/2)

	for _, apiKey := range activeKeys {
		metrics := m.lookupKeyLocked(baseURL, apiKey, channelIndex)
		if metrics == nil || len(metrics.recentResults) < minRequests {
			continue
		}

		if m.calculateKeyFailureRateInternal(metrics) >= m.failureThreshold {
			return false
		}
	}

	return true
}

func (m *MetricsManager) CalculateChannelFailureRate(baseURL string, activeKeys []string, channelIndex int) float64 {
	if len(activeKeys) == 0 {
		return 0
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var total, failures int
	for _, metrics := range m.existingKeyMetrics([]string{baseURL}, activeKeys, channelIndex) {
		total += len(metrics.recentResults)
		failures += countFailures(metrics.recentResults)
	}

	if total == 0 {
		return 0
	}
	return float64(failures) / float64(total)
}

// ResetKeyFailureState 重置单个 Key 的熔断/失败状态（保留历史统计与总量计数）。
// 用于“恢复熔断”场景：清零连续失败、清空滑动窗口、解除熔断标记。
func (m *MetricsManager) ResetKeyFailureState(baseURL, apiKey string, channelIndex int) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if metrics := m.lookupKeyLocked(baseURL, apiKey, channelIndex); metrics != nil {
		metrics.ConsecutiveFailures = 0
		metrics.recentResults = make([]bool, 0, m.windowSize)
		metrics.CircuitBrokenAt = nil
		log.Printf("[Metrics-Reset] Key [%s] (%s) 熔断状态已重置（保留历史统计）", metrics.KeyMask, upstreamreq.RedactURL(metrics.BaseURL))
	}
}

// Stop 停止并等待后台清理退出；并发或重复调用共享同一次关闭。
func (m *MetricsManager) Stop() {
	m.stopOnce.Do(func() { close(m.stopCh) })
	<-m.doneCh
}

// DeleteKeysForChannel 删除指定渠道的所有内存指标
// baseURLs: 渠道的所有 BaseURL（支持多端点 failover）
// apiKeys: 渠道的所有 API Key
// channelIndex: 渠道索引（与渠道一一对应，用于区分同 URL 同 Key 的不同渠道）
// 返回所有可能的 metricsKey 列表（无论内存中是否存在，用于后续清理持久化数据）
func (m *MetricsManager) DeleteKeysForChannel(baseURLs, apiKeys []string, channelIndex int) []string {
	m.mu.Lock()
	defer m.mu.Unlock()

	var allKeys []string
	var deletedFromMemory int

	for _, baseURL := range baseURLs {
		for _, apiKey := range apiKeys {
			delete(m.keyByTuple, keyLookup{baseURL: baseURL, apiKey: apiKey, channelIndex: channelIndex})
			metricsKey := generateMetricsKey(baseURL, apiKey, channelIndex)
			allKeys = append(allKeys, metricsKey)
			if _, exists := m.keyMetrics[metricsKey]; exists {
				delete(m.keyMetrics, metricsKey)
				deletedFromMemory++
			}
		}
	}

	if deletedFromMemory > 0 {
		log.Printf("[Metrics-Delete] 已删除 %d 个内存指标记录", deletedFromMemory)
	}

	return allKeys
}

// DeleteChannelMetrics 删除渠道的所有指标数据（内存 + 持久化）
// baseURLs: 渠道的所有 BaseURL（支持多端点 failover）
// apiKeys: 渠道的所有 API Key
// channelIndex: 渠道索引
// 返回被删除的持久化记录数
func (m *MetricsManager) DeleteChannelMetrics(baseURLs, apiKeys []string, channelIndex int) int64 {
	// 1. 删除内存指标，获取 metricsKey 列表
	deletedKeys := m.DeleteKeysForChannel(baseURLs, apiKeys, channelIndex)

	// 2. 删除持久化数据（使用内部 apiType，避免外部误传）
	if m.store != nil && len(deletedKeys) > 0 {
		deleted, err := m.store.DeleteRecordsByMetricsKeys(deletedKeys, m.apiType)
		if err != nil {
			log.Printf("[Metrics-Delete] 警告: 删除持久化指标记录失败: %v", err)
			return 0
		}
		if deleted > 0 {
			log.Printf("[Metrics-Delete] 已删除 %d 条 %s 持久化指标记录", deleted, m.apiType)
		}
		return deleted
	}

	return 0
}

// cleanupCircuitBreakers 后台任务：定期检查并恢复超时的熔断 Key，清理过期指标
func (m *MetricsManager) cleanupCircuitBreakers() {
	defer close(m.doneCh)
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	lastCleanup := time.Now()

	for {
		select {
		case now := <-ticker.C:
			m.recoverExpiredCircuitBreakers()
			if now.Sub(lastCleanup) >= m.cleanupIntervalProvider() {
				m.cleanupStaleKeys()
				lastCleanup = now
			}
		case <-m.stopCh:
			return
		}
	}
}

// recoverExpiredCircuitBreakers 恢复超时的熔断 Key
func (m *MetricsManager) recoverExpiredCircuitBreakers() {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	for _, metrics := range m.keyMetrics {
		if metrics.CircuitBrokenAt != nil {
			elapsed := now.Sub(*metrics.CircuitBrokenAt)
			if elapsed > m.circuitRecoveryTime {
				// 重置熔断状态
				metrics.ConsecutiveFailures = 0
				metrics.recentResults = make([]bool, 0, m.windowSize)
				metrics.CircuitBrokenAt = nil
				log.Printf("[Metrics-Circuit] Key [%s] (%s) 熔断自动恢复（已超过 %v）", metrics.KeyMask, upstreamreq.RedactURL(metrics.BaseURL), m.circuitRecoveryTime)
			}
		}
	}
}

// cleanupStaleKeys 清理过期的 Key 指标（超过 48 小时无活动）
func (m *MetricsManager) cleanupStaleKeys() {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := time.Now()
	staleThreshold := 48 * time.Hour
	var removed []string
	var removedSet map[*KeyMetrics]struct{}

	for key, metrics := range m.keyMetrics {
		// 首个请求结算前可能还没有成败时间，不能丢弃待回写的索引。
		if len(metrics.pendingHistoryIdx) > 0 || atomic.LoadInt64(&metrics.ActiveRequests) > 0 {
			continue
		}
		var lastActivity time.Time
		if n := len(metrics.requestHistory); n > 0 {
			lastActivity = metrics.requestHistory[n-1].Timestamp
		}
		if metrics.LastSuccessAt != nil && metrics.LastSuccessAt.After(lastActivity) {
			lastActivity = *metrics.LastSuccessAt
		}
		if metrics.LastFailureAt != nil && metrics.LastFailureAt.After(lastActivity) {
			lastActivity = *metrics.LastFailureAt
		}

		// 如果从未有活动或超过阈值，删除
		if lastActivity.IsZero() || now.Sub(lastActivity) > staleThreshold {
			delete(m.keyMetrics, key)
			removed = append(removed, metrics.KeyMask)
			if removedSet == nil {
				removedSet = make(map[*KeyMetrics]struct{})
			}
			removedSet[metrics] = struct{}{}
		}
	}
	if len(removedSet) > 0 {
		for tuple, metrics := range m.keyByTuple {
			if _, dropped := removedSet[metrics]; dropped {
				delete(m.keyByTuple, tuple)
			}
		}
	}

	if len(removed) > 0 {
		log.Printf("[Metrics-Cleanup] 清理了 %d 个过期 Key 指标: %v", len(removed), removed)
	}
}

// GetCircuitRecoveryTime 获取熔断恢复时间
func (m *MetricsManager) GetCircuitRecoveryTime() time.Duration {
	return m.circuitRecoveryTime
}

// GetFailureThreshold 获取失败率阈值
func (m *MetricsManager) GetFailureThreshold() float64 {
	return m.failureThreshold
}

// GetWindowSize 获取滑动窗口大小
func (m *MetricsManager) GetWindowSize() int {
	return m.windowSize
}

// ShouldSuspendKey 判断单个 Key 是否应该熔断
func (m *MetricsManager) ShouldSuspendKey(baseURL, apiKey string, channelIndex int) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if !m.circuitEnabledLocked() {
		return false
	}

	metrics := m.lookupKeyLocked(baseURL, apiKey, channelIndex)
	if metrics == nil {
		return false
	}

	// 最小请求数保护：至少 max(3, windowSize/2) 次请求才判断
	minRequests := max(3, m.windowSize/2)
	if len(metrics.recentResults) < minRequests {
		return false
	}

	return m.calculateKeyFailureRateInternal(metrics) >= m.failureThreshold
}

// SyncToProfile 将现有指标同步到性能画像（用于初始化）
func (m *MetricsManager) SyncToProfile(pm *ProfileManager, baseURL string, apiKeys []string, model string, identity ProfileIdentity) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	profile := pm.GetOrCreateProfile(baseURL, apiKeys, model, identity)
	if profile == nil {
		return
	}

	var totalReq, totalSuccess int64
	var recentSuccessCount, totalRecent int
	for _, km := range m.existingKeyMetrics([]string{baseURL}, apiKeys, identity.Index) {
		totalReq += km.RequestCount
		totalSuccess += km.SuccessCount
		totalRecent += len(km.recentResults)
		recentSuccessCount += len(km.recentResults) - countFailures(km.recentResults)
	}

	profile.mu.Lock()
	defer profile.mu.Unlock()

	if totalReq > 0 {
		profile.SuccessRate = float64(totalSuccess) / float64(totalReq) * 100
	} else {
		profile.SuccessRate = 100.0
	}

	if totalRecent > 0 {
		profile.RecentSuccessRate = float64(recentSuccessCount) / float64(totalRecent) * 100
	} else {
		profile.RecentSuccessRate = profile.SuccessRate
	}
}
