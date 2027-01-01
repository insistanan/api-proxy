package metrics

import (
	"log"
	"slices"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
)

type keyOutcome uint8

const (
	keyFailed keyOutcome = iota
	keySucceeded
	keyRateLimited
)

func (m *MetricsManager) RecordFailure(baseURL, apiKey string, channelIndex int) {
	m.recordDirectResult(baseURL, apiKey, channelIndex, false, nil)
}

func (m *MetricsManager) recordDirectResult(baseURL, apiKey string, channelIndex int, success bool, usage *types.Usage) {
	m.mu.Lock()
	metrics := m.getOrCreateKey(baseURL, apiKey, channelIndex)
	outcome := keyFailed
	if success {
		outcome = keySucceeded
	}
	rec, persist := m.recordResultLocked(metrics, baseURL, -1, outcome, usage)
	store := m.store
	m.mu.Unlock()
	if persist && store != nil {
		store.AddRecord(rec)
	}
}

// RecordRequestConnected 记录“开始发起上游请求（TCP 建连阶段）”的请求（用于更实时的活跃度统计）。
// 返回 requestID，用于后续在请求结束时回写成功/失败与 token。
func (m *MetricsManager) RecordRequestConnected(baseURL, apiKey string, channelIndex int, model string) uint64 {
	return m.recordRequestConnectedAt(baseURL, apiKey, channelIndex, model, time.Now())
}

func (m *MetricsManager) recordRequestConnectedAt(baseURL, apiKey string, channelIndex int, model string, timestamp time.Time) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()

	metrics := m.getOrCreateKey(baseURL, apiKey, channelIndex)
	// RequestCount 改为在 finalize 阶段统一增加，避免 fallback 路径二次计数

	m.nextRequestID++
	requestID := m.nextRequestID

	if metrics.pendingHistoryIdx == nil {
		metrics.pendingHistoryIdx = make(map[uint64]int)
	}

	metrics.appendHistory(RequestRecord{
		Timestamp: timestamp,
		Success:   true, // 先按成功计数；结束时会回写真实结果
		Model:     model,
	})
	metrics.pendingHistoryIdx[requestID] = len(metrics.requestHistory) - 1

	// 清理历史并同步修正索引
	m.cleanupHistoryLocked(metrics)

	return requestID
}

// RecordRequestFinalizeSuccess 回写 RecordRequestConnected 登记的请求结果。
func (m *MetricsManager) RecordRequestFinalizeSuccess(baseURL, apiKey string, channelIndex int, requestID uint64, usage *types.Usage) {
	m.finalizeResult(baseURL, apiKey, channelIndex, requestID, keySucceeded, usage)
}

func (m *MetricsManager) RecordRequestFinalizeFailure(baseURL, apiKey string, channelIndex int, requestID uint64) {
	m.finalizeResult(baseURL, apiKey, channelIndex, requestID, keyFailed, nil)
}

// RecordRequestFinalizeRateLimit 保留失败历史，但不触发或解除熔断。
func (m *MetricsManager) RecordRequestFinalizeRateLimit(baseURL, apiKey string, channelIndex int, requestID uint64) {
	m.finalizeResult(baseURL, apiKey, channelIndex, requestID, keyRateLimited, nil)
}

func (m *MetricsManager) finalizeResult(baseURL, apiKey string, channelIndex int, requestID uint64, outcome keyOutcome, usage *types.Usage) {
	m.mu.Lock()
	metrics := m.getOrCreateKey(baseURL, apiKey, channelIndex)
	rec, persist := m.recordResultLocked(metrics, baseURL, takePendingRequest(metrics, requestID), outcome, usage)
	store := m.store
	m.mu.Unlock()
	if persist && store != nil {
		store.AddRecord(rec)
	}
}

func takePendingRequest(metrics *KeyMetrics, requestID uint64) int {
	if metrics != nil {
		if idx, ok := metrics.pendingHistoryIdx[requestID]; ok && idx >= 0 && idx < len(metrics.requestHistory) {
			delete(metrics.pendingHistoryIdx, requestID)
			return idx
		}
	}
	return -1
}

func (m *MetricsManager) recordResultLocked(metrics *KeyMetrics, baseURL string, idx int, outcome keyOutcome, usage *types.Usage) (PersistentRecord, bool) {
	success := outcome == keySucceeded
	now := time.Now()
	metrics.RequestCount++
	if success {
		metrics.SuccessCount++
		metrics.ConsecutiveFailures = 0
		metrics.LastSuccessAt = &now
		if metrics.CircuitBrokenAt != nil {
			metrics.CircuitBrokenAt = nil
			log.Printf("[Metrics-Circuit] Key [%s] (%s) 因请求成功退出熔断状态", metrics.KeyMask, upstreamreq.RedactURL(metrics.BaseURL))
		}
	} else {
		metrics.FailureCount++
		if outcome == keyFailed {
			metrics.ConsecutiveFailures++
		}
		metrics.LastFailureAt = &now
	}
	if outcome != keyRateLimited {
		m.appendToWindowKey(metrics, success)
	}
	if outcome == keyFailed && metrics.CircuitBrokenAt == nil && m.isKeyCircuitBroken(metrics) {
		metrics.CircuitBrokenAt = &now
		log.Printf("[Metrics-Circuit] Key [%s] (%s) 进入熔断状态（失败率: %.1f%%）", metrics.KeyMask, upstreamreq.RedactURL(metrics.BaseURL), m.calculateKeyFailureRateInternal(metrics)*100)
	}

	record := RequestRecord{Timestamp: now, Success: success, SkipCircuit: outcome == keyRateLimited}
	if idx >= 0 {
		pending := metrics.requestHistory[idx]
		record.Timestamp, record.Model = pending.Timestamp, pending.Model
	}
	if success {
		record.InputTokens, record.OutputTokens, record.CacheCreationInputTokens, record.CacheReadInputTokens, record.InputTotalTokens = usageTokens(metrics, usage)
	}
	if idx >= 0 {
		metrics.requestHistory[idx] = record
	} else {
		metrics.appendHistory(record)
		m.cleanupHistoryAtLocked(metrics, now)
	}
	if m.store == nil {
		return PersistentRecord{}, false
	}
	// 历史曲线保留失败请求的模型，持久化的失败记录历来不写模型。
	model := ""
	if record.Success {
		model = record.Model
	}
	return PersistentRecord{
		MetricsKey:          metrics.MetricsKey,
		BaseURL:             baseURL,
		KeyMask:             metrics.KeyMask,
		Timestamp:           record.Timestamp,
		Model:               model,
		Success:             record.Success,
		SkipCircuit:         record.SkipCircuit,
		InputTokens:         record.InputTokens,
		InputTotalTokens:    record.InputTotalTokens,
		OutputTokens:        record.OutputTokens,
		CacheCreationTokens: record.CacheCreationInputTokens,
		CacheReadTokens:     record.CacheReadInputTokens,
		APIType:             m.apiType,
	}, true
}

// RecordRequestFinalizeNeutral 结束不代表上游质量的请求，不计入成功率或熔断。
func (m *MetricsManager) RecordRequestFinalizeNeutral(baseURL, apiKey string, channelIndex int, requestID uint64) {
	m.recordRequestFinalizeNeutral(baseURL, apiKey, channelIndex, requestID, false)
}

// RecordRequestFinalizeClientCancel 记录客户端取消（计入总请求数，但不计入成功率窗口）。
func (m *MetricsManager) RecordRequestFinalizeClientCancel(baseURL, apiKey string, channelIndex int, requestID uint64) {
	m.recordRequestFinalizeNeutral(baseURL, apiKey, channelIndex, requestID, true)
}

func (m *MetricsManager) recordRequestFinalizeNeutral(baseURL, apiKey string, channelIndex int, requestID uint64, countRequest bool) {
	m.mu.Lock()
	defer m.mu.Unlock()

	metrics := m.lookupKeyLocked(baseURL, apiKey, channelIndex)
	idx := takePendingRequest(metrics, requestID)
	if idx < 0 {
		return
	}
	if countRequest {
		metrics.RequestCount++
	}

	// 从历史记录中移除（中性结果不进入成功率历史）
	metrics.requestHistory = slices.Delete(metrics.requestHistory, idx, idx+1)
	// 只有删掉最后一对逆序记录的一端时，才需要向前找新的分界点。
	if last := metrics.lastInversion; last > 0 && idx <= last {
		if idx < last {
			metrics.lastInversion--
		}
		if idx >= last-1 {
			history := metrics.requestHistory
			i := min(metrics.lastInversion, len(history)-1)
			for i > 0 && !history[i].Timestamp.Before(history[i-1].Timestamp) {
				i--
			}
			metrics.lastInversion = i
		}
	}
	// 更新后续索引
	for rid, ridx := range metrics.pendingHistoryIdx {
		if ridx > idx {
			metrics.pendingHistoryIdx[rid] = ridx - 1
		}
	}
}

// RecordRequestStart 记录请求开始（增加进行中计数）
func (m *MetricsManager) RecordRequestStart(baseURL, apiKey string, channelIndex int) {
	tuple := keyLookup{baseURL: baseURL, apiKey: apiKey, channelIndex: channelIndex}
	m.mu.RLock()
	if metrics, exists := m.keyByTuple[tuple]; exists {
		atomic.AddInt64(&metrics.ActiveRequests, 1)
		m.mu.RUnlock()
		return
	}
	m.mu.RUnlock()

	m.mu.Lock()
	metrics := m.getOrCreateKey(baseURL, apiKey, channelIndex)
	atomic.AddInt64(&metrics.ActiveRequests, 1)
	m.mu.Unlock()
}

// RecordRequestEnd 记录请求结束（减少进行中计数）
func (m *MetricsManager) RecordRequestEnd(baseURL, apiKey string, channelIndex int) {
	m.mu.RLock()
	metrics := m.lookupKeyLocked(baseURL, apiKey, channelIndex)
	if metrics != nil {
		for {
			cur := atomic.LoadInt64(&metrics.ActiveRequests)
			if cur <= 0 {
				break
			}
			if atomic.CompareAndSwapInt64(&metrics.ActiveRequests, cur, cur-1) {
				break
			}
		}
	}
	m.mu.RUnlock()
}

// isKeyCircuitBroken 判断 Key 是否达到熔断条件（内部方法，调用前需持有锁）
func (m *MetricsManager) isKeyCircuitBroken(metrics *KeyMetrics) bool {
	if !m.circuitEnabledLocked() {
		return false
	}
	// 最小请求数保护：至少 max(3, windowSize/2) 次请求才判断熔断
	minRequests := max(3, m.windowSize/2)
	if len(metrics.recentResults) < minRequests {
		return false
	}
	return m.calculateKeyFailureRateInternal(metrics) >= m.failureThreshold
}

// calculateKeyFailureRateInternal 计算 Key 失败率（内部方法，调用前需持有锁）
func (m *MetricsManager) calculateKeyFailureRateInternal(metrics *KeyMetrics) float64 {
	if len(metrics.recentResults) == 0 {
		return 0
	}
	return float64(countFailures(metrics.recentResults)) / float64(len(metrics.recentResults))
}

func countFailures(results []bool) int {
	failures := 0
	for _, success := range results {
		if !success {
			failures++
		}
	}
	return failures
}

// appendToWindowKey 向 Key 滑动窗口添加记录（满窗原地左移，避免底层数组漂移重分配）
func (m *MetricsManager) appendToWindowKey(metrics *KeyMetrics, success bool) {
	if len(metrics.recentResults) < m.windowSize {
		metrics.recentResults = append(metrics.recentResults, success)
		return
	}
	copy(metrics.recentResults, metrics.recentResults[1:])
	metrics.recentResults[len(metrics.recentResults)-1] = success
}

func (key *KeyMetrics) appendHistory(record RequestRecord) {
	if n := len(key.requestHistory); n > 0 && record.Timestamp.Before(key.requestHistory[n-1].Timestamp) {
		key.lastInversion = n
	}
	key.requestHistory = append(key.requestHistory, record)
}

// cleanupHistoryLocked 按时间和数量保留历史，并按同一个偏移修正待处理索引。
func (m *MetricsManager) cleanupHistoryLocked(metrics *KeyMetrics) {
	m.cleanupHistoryAtLocked(metrics, time.Now())
}

func (m *MetricsManager) cleanupHistoryAtLocked(metrics *KeyMetrics, now time.Time) {
	if metrics == nil || len(metrics.requestHistory) == 0 {
		return
	}
	cutoff := now.Add(-24 * time.Hour)
	history := metrics.requestHistory
	first := 0
	for first < len(history) && !history[first].Timestamp.After(cutoff) {
		first++
	}
	switch {
	case first == len(history):
		metrics.requestHistory = history[:0]
		clear(metrics.pendingHistoryIdx)
	default:
		first = max(first, len(history)-maxRequestHistoryPerKey)
		if first > 0 {
			metrics.requestHistory = history[first:]
			for id, idx := range metrics.pendingHistoryIdx {
				if idx < first {
					delete(metrics.pendingHistoryIdx, id)
				} else {
					metrics.pendingHistoryIdx[id] = idx - first
				}
			}
		}
	}
	metrics.lastInversion = max(0, metrics.lastInversion-first)
	// 截断只前移起点；容量远超历史长度时再复制，释放原数组。
	if cap(metrics.requestHistory) > maxRequestHistoryPerKey/2 && cap(metrics.requestHistory) > 4*len(metrics.requestHistory) {
		shrunken := make([]RequestRecord, len(metrics.requestHistory))
		copy(shrunken, metrics.requestHistory)
		metrics.requestHistory = shrunken
	}
}

// usageTokens 按与请求日志、用量账本相同的口径提取指标 token；数据异常带 Key 上下文记录。
func usageTokens(metrics *KeyMetrics, usage *types.Usage) (input, output, cacheCreation, cacheRead, inputTotal int64) {
	tokens, err := tokenusage.AttemptNumbers(usage)
	if err != nil {
		log.Printf("[Metrics-Usage] Key [%s] (%s) 用量数据异常: %v", metrics.KeyMask, upstreamreq.RedactURL(metrics.BaseURL), err)
	}
	if usage != nil {
		output = int64(usage.OutputTokens)
	}
	return tokens.Input, output, tokens.CacheCreation, tokens.CacheRead, tokens.InputTotal
}
