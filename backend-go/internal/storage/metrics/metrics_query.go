package metrics

import (
	"insistanan/api-proxy/internal/protocol/codec"
	"iter"
	"slices"
	"sort"
	"sync/atomic"
	"time"
)

// GetKeyMetrics 获取单个 Key 的指标
func (m *MetricsManager) GetKeyMetrics(baseURL, apiKey string, channelIndex int) *KeyMetrics {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if metrics := m.lookupKeyLocked(baseURL, apiKey, channelIndex); metrics != nil {
		// 返回副本
		return &KeyMetrics{
			MetricsKey:          metrics.MetricsKey,
			BaseURL:             metrics.BaseURL,
			KeyMask:             metrics.KeyMask,
			RequestCount:        metrics.RequestCount,
			SuccessCount:        metrics.SuccessCount,
			FailureCount:        metrics.FailureCount,
			ConsecutiveFailures: metrics.ConsecutiveFailures,
			ActiveRequests:      atomic.LoadInt64(&metrics.ActiveRequests),
			LastSuccessAt:       metrics.LastSuccessAt,
			LastFailureAt:       metrics.LastFailureAt,
			CircuitBrokenAt:     metrics.CircuitBrokenAt,
		}
	}
	return nil
}

// existingKeyMetrics requires the manager lock and preserves URL/key iteration order.
func (m *MetricsManager) existingKeyMetrics(baseURLs, keys []string, channelIndex int) iter.Seq2[string, *KeyMetrics] {
	return func(yield func(string, *KeyMetrics) bool) {
		for _, baseURL := range baseURLs {
			for _, key := range keys {
				if metrics := m.lookupKeyLocked(baseURL, key, channelIndex); metrics != nil && !yield(key, metrics) {
					return
				}
			}
		}
	}
}

// KeyUsageInfo Key 使用信息（用于排序筛选）
type KeyUsageInfo struct {
	APIKey       string
	KeyMask      string
	RequestCount int64
	LastUsedAt   *time.Time
}

// GetChannelKeyUsageInfoMultiURL 获取渠道 Key 使用信息（支持多 URL 聚合）
func (m *MetricsManager) GetChannelKeyUsageInfoMultiURL(baseURLs []string, apiKeys []string, channelIndex int) []KeyUsageInfo {
	if len(baseURLs) == 0 {
		return []KeyUsageInfo{}
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	infos := make([]KeyUsageInfo, 0, len(apiKeys))

	for _, apiKey := range apiKeys {
		var keyMask string
		var requestCount int64
		var lastUsedAt *time.Time
		hasMetrics := false
		for _, metrics := range m.existingKeyMetrics(baseURLs, []string{apiKey}, channelIndex) {
			hasMetrics = true
			if keyMask == "" {
				keyMask = metrics.KeyMask
			}
			requestCount += metrics.RequestCount
			// 优先使用每个地址的成功时间，没有再取失败时间。
			usedAt := metrics.LastSuccessAt
			if usedAt == nil {
				usedAt = metrics.LastFailureAt
			}
			lastUsedAt = latestTime(lastUsedAt, usedAt)
		}
		if !hasMetrics {
			keyMask = codec.MaskAPIKey(apiKey)
		}

		infos = append(infos, KeyUsageInfo{
			APIKey:       apiKey,
			KeyMask:      keyMask,
			RequestCount: requestCount,
			LastUsedAt:   lastUsedAt,
		})
	}

	// 按最近使用时间排序（最近的在前面）
	sort.Slice(infos, func(i, j int) bool {
		if infos[i].LastUsedAt == nil && infos[j].LastUsedAt == nil {
			return infos[i].RequestCount > infos[j].RequestCount // 都未使用时，按访问量排序
		}
		if infos[i].LastUsedAt == nil {
			return false // i 未使用，排后面
		}
		if infos[j].LastUsedAt == nil {
			return true // j 未使用，i 排前面
		}
		return infos[i].LastUsedAt.After(*infos[j].LastUsedAt)
	})

	return infos
}

// SelectTopKeys 筛选展示的 Key
// 策略：先取最近使用的 5 个，再从其他 Key 中按访问量补全到 10 个
func SelectTopKeys(infos []KeyUsageInfo, maxDisplay int) []KeyUsageInfo {
	if len(infos) <= maxDisplay {
		return infos
	}

	recentCount := min(5, len(infos))
	result := append(make([]KeyUsageInfo, 0, maxDisplay), infos[:recentCount]...)
	if need := maxDisplay - recentCount; need > 0 {
		other := slices.Clone(infos[recentCount:])
		sort.Slice(other, func(i, j int) bool { return other[i].RequestCount > other[j].RequestCount })
		result = append(result, other[:min(need, len(other))]...)
	}
	return result
}

// ============ 多 URL 聚合指标响应 ============

// MetricsResponse API 响应结构
type MetricsResponse struct {
	ChannelIndex        int                        `json:"channelIndex"`
	RequestCount        int64                      `json:"requestCount"`
	SuccessCount        int64                      `json:"successCount"`
	FailureCount        int64                      `json:"failureCount"`
	SuccessRate         float64                    `json:"successRate"`
	ErrorRate           float64                    `json:"errorRate"`
	ConsecutiveFailures int64                      `json:"consecutiveFailures"`
	ActiveRequests      int64                      `json:"activeRequests"` // 进行中请求数
	Latency             int64                      `json:"latency"`
	LastSuccessAt       *string                    `json:"lastSuccessAt,omitempty"`
	LastFailureAt       *string                    `json:"lastFailureAt,omitempty"`
	CircuitBrokenAt     *string                    `json:"circuitBrokenAt,omitempty"`
	TimeWindows         map[string]TimeWindowStats `json:"timeWindows,omitempty"`
	KeyMetrics          []*KeyMetricsResponse      `json:"keyMetrics,omitempty"` // 各 Key 的详细指标
}

// KeyMetricsResponse 单个 Key 的 API 响应
type KeyMetricsResponse struct {
	KeyMask             string  `json:"keyMask"`
	RequestCount        int64   `json:"requestCount"`
	SuccessCount        int64   `json:"successCount"`
	FailureCount        int64   `json:"failureCount"`
	SuccessRate         float64 `json:"successRate"`
	ConsecutiveFailures int64   `json:"consecutiveFailures"`
	CircuitBroken       bool    `json:"circuitBroken"`
}

// ToResponseMultiURL 转换为 API 响应格式（支持多 BaseURL 聚合）
// baseURLs: 渠道配置的所有 BaseURL（用于多端点 failover 场景）
// historicalKeys: 历史 API Key（用于统计聚合，只计入总数不显示在 KeyMetrics 中）
func (m *MetricsManager) ToResponseMultiURL(channelIndex int, baseURLs []string, activeKeys []string, latency int64, historicalKeys ...[]string) *MetricsResponse {
	resp := &MetricsResponse{ChannelIndex: channelIndex, Latency: latency, SuccessRate: 100}
	if len(baseURLs) == 0 || len(activeKeys) == 0 {
		return resp
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	keyMetrics := make(map[string]*KeyMetricsResponse)
	var latestSuccess, latestFailure, latestCircuitBroken *time.Time
	var totalRecent, failedRecent int
	for apiKey, metrics := range m.existingKeyMetrics(baseURLs, activeKeys, channelIndex) {
		addRequestCounts(resp, metrics)
		resp.ActiveRequests += atomic.LoadInt64(&metrics.ActiveRequests)
		resp.ConsecutiveFailures = max(resp.ConsecutiveFailures, metrics.ConsecutiveFailures)
		totalRecent += len(metrics.recentResults)
		failedRecent += countFailures(metrics.recentResults)
		latestSuccess = latestTime(latestSuccess, metrics.LastSuccessAt)
		latestFailure = latestTime(latestFailure, metrics.LastFailureAt)
		latestCircuitBroken = latestTime(latestCircuitBroken, metrics.CircuitBrokenAt)

		key := keyMetrics[apiKey]
		if key == nil {
			key = &KeyMetricsResponse{KeyMask: metrics.KeyMask, SuccessRate: 100}
			keyMetrics[apiKey] = key
		}
		key.RequestCount += metrics.RequestCount
		key.SuccessCount += metrics.SuccessCount
		key.FailureCount += metrics.FailureCount
		key.ConsecutiveFailures = max(key.ConsecutiveFailures, metrics.ConsecutiveFailures)
		key.CircuitBroken = key.CircuitBroken || metrics.CircuitBrokenAt != nil
	}

	// 历史 Key 只影响累计请求计数。
	if len(historicalKeys) > 0 {
		for _, metrics := range m.existingKeyMetrics(baseURLs, historicalKeys[0], channelIndex) {
			addRequestCounts(resp, metrics)
		}
	}
	for _, apiKey := range activeKeys {
		if key := keyMetrics[apiKey]; key != nil {
			if key.RequestCount > 0 {
				key.SuccessRate = historyPercent(key.SuccessCount, key.RequestCount)
			}
			resp.KeyMetrics = append(resp.KeyMetrics, key)
		}
	}
	if totalRecent > 0 {
		failureRate := float64(failedRecent) / float64(totalRecent)
		resp.SuccessRate, resp.ErrorRate = (1-failureRate)*100, failureRate*100
	}

	if latestSuccess != nil {
		t := latestSuccess.Format(time.RFC3339)
		resp.LastSuccessAt = &t
	}
	if latestFailure != nil {
		t := latestFailure.Format(time.RFC3339)
		resp.LastFailureAt = &t
	}
	if latestCircuitBroken != nil {
		t := latestCircuitBroken.Format(time.RFC3339)
		resp.CircuitBrokenAt = &t
	}

	// 熔断关闭时不再暴露历史熔断态，避免界面显示“已熔断”但调度照常放行。
	if !m.circuitEnabledLocked() {
		resp.CircuitBrokenAt = nil
		for _, key := range resp.KeyMetrics {
			key.CircuitBroken = false
		}
	}

	// 计算聚合的时间窗口统计（多 URL 版本）
	resp.TimeWindows = m.calculateAggregatedTimeWindowsMultiURL(baseURLs, activeKeys, channelIndex)

	return resp
}

// latestTime 返回 current 与 candidate 中较新的非 nil 时间。
func latestTime(current, candidate *time.Time) *time.Time {
	if candidate != nil && (current == nil || candidate.After(*current)) {
		return candidate
	}
	return current
}

// addRequestCounts 把单条 Key 指标的请求、成功、失败计数累加到渠道响应。
func addRequestCounts(resp *MetricsResponse, metrics *KeyMetrics) {
	resp.RequestCount += metrics.RequestCount
	resp.SuccessCount += metrics.SuccessCount
	resp.FailureCount += metrics.FailureCount
}

// calculateAggregatedTimeWindowsMultiURL 计算聚合的时间窗口统计（多 URL 版本，内部方法，调用前需持有锁）
func (m *MetricsManager) calculateAggregatedTimeWindowsMultiURL(baseURLs []string, activeKeys []string, channelIndex int) map[string]TimeWindowStats {
	now := time.Now()
	windows := [...]struct {
		label      string
		cutoff     time.Time
		usage      GlobalHistoryDataPoint
		cacheInput int64
	}{
		{label: "15m", cutoff: now.Add(-15 * time.Minute)},
		{label: "1h", cutoff: now.Add(-time.Hour)},
		{label: "6h", cutoff: now.Add(-6 * time.Hour)},
		{label: "24h", cutoff: now.Add(-24 * time.Hour)},
	}

	// 同一条记录的上游输入口径只归一一次，所有命中的窗口共享结果。
	for _, key := range m.existingKeyMetrics(baseURLs, activeKeys, channelIndex) {
		for _, record := range key.requestHistory {
			if !record.Timestamp.After(windows[len(windows)-1].cutoff) {
				continue
			}
			input := observedCacheInput(record)
			for i := range windows {
				window := &windows[i]
				if record.Timestamp.After(window.cutoff) {
					window.usage.addRecord(record)
					window.cacheInput += input
				}
			}
		}
	}

	result := make(map[string]TimeWindowStats, len(windows))
	for _, window := range windows {
		u := window.usage
		rate := float64(100)
		if u.RequestCount > 0 {
			rate = historyPercent(u.SuccessCount, u.RequestCount)
		}
		result[window.label] = TimeWindowStats{
			RequestCount: u.RequestCount, SuccessCount: u.SuccessCount, FailureCount: u.FailureCount,
			SuccessRate: rate, InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
			CacheCreationTokens: u.CacheCreationTokens, CacheReadTokens: u.CacheReadTokens,
			CacheHitRate: historyPercent(u.CacheReadTokens, window.cacheInput),
		}
	}
	return result
}
