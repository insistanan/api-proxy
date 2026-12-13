package metrics

import (
	"crypto/sha256"
	"encoding/hex"
	"insistanan/api-proxy/internal/protocol/codec"
	"log"
	"slices"
	"strconv"
	"time"
)

const (
	// 与 config.DefaultEnvConfig 的 MetricsWindowSize / MetricsFailureThreshold 保持一致：
	// 上游本身不稳时，窗口过小或阈值过低会让 Key 级熔断过度敏感。
	defaultWindowSize       = 20
	defaultFailureThreshold = 0.7
	defaultCircuitRecovery  = 15 * time.Minute
)

// NewMetricsManager 创建指标管理器
func NewMetricsManager() *MetricsManager {
	return NewMetricsManagerWithConfig(defaultWindowSize, defaultFailureThreshold)
}

// NewMetricsManagerWithConfig 创建带配置的指标管理器
func NewMetricsManagerWithConfig(windowSize int, failureThreshold float64) *MetricsManager {
	m := newMetricsManager(windowSize, failureThreshold)
	go m.cleanupCircuitBreakers()
	return m
}

func newMetricsManager(windowSize int, failureThreshold float64) *MetricsManager {
	if windowSize < 3 {
		windowSize = 3
	}
	if failureThreshold <= 0 || failureThreshold > 1 {
		failureThreshold = defaultFailureThreshold
	}
	return &MetricsManager{
		keyMetrics:              make(map[string]*KeyMetrics),
		keyByTuple:              make(map[keyLookup]*KeyMetrics),
		windowSize:              windowSize,
		failureThreshold:        failureThreshold,
		circuitRecoveryTime:     defaultCircuitRecovery,
		cleanupIntervalProvider: func() time.Duration { return time.Hour },
		stopCh:                  make(chan struct{}),
		doneCh:                  make(chan struct{}),
	}
}

// NewMetricsManagerWithPersistence 创建带持久化的指标管理器
func NewMetricsManagerWithPersistence(windowSize int, failureThreshold float64, store PersistenceStore, apiType string, cleanupInterval ...func() time.Duration) *MetricsManager {
	m := newMetricsManager(windowSize, failureThreshold)
	m.store, m.apiType = store, apiType
	if len(cleanupInterval) > 0 && cleanupInterval[0] != nil {
		m.cleanupIntervalProvider = cleanupInterval[0]
	}

	// 从持久化存储加载历史数据
	if store != nil {
		if err := m.loadFromStore(); err != nil {
			log.Printf("[Metrics-Load] 警告: [%s] 加载历史指标数据失败: %v", apiType, err)
		}
	}

	// 启动后台熔断恢复任务
	go m.cleanupCircuitBreakers()
	return m
}

// loadFromStore 从持久化存储加载数据
func (m *MetricsManager) loadFromStore() error {
	if m.store == nil {
		return nil
	}

	// 加载最近 24 小时的数据
	since := time.Now().Add(-24 * time.Hour)
	records, err := m.store.LoadRecords(since, m.apiType)
	if err != nil {
		return err
	}

	if len(records) == 0 {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// 重建内存中的 KeyMetrics
	for _, r := range records {
		metrics := m.getOrCreateKeyLocked(r.BaseURL, r.MetricsKey, r.KeyMask)

		// 重建请求历史
		metrics.requestHistory = append(metrics.requestHistory, RequestRecord{
			Timestamp:                r.Timestamp,
			Success:                  r.Success,
			InputTokens:              r.InputTokens,
			InputTotalTokens:         r.InputTotalTokens,
			OutputTokens:             r.OutputTokens,
			CacheCreationInputTokens: r.CacheCreationTokens,
			CacheReadInputTokens:     r.CacheReadTokens,
			Model:                    r.Model,
		})

		// 更新聚合计数
		metrics.RequestCount++
		if r.Success {
			metrics.SuccessCount++
			if metrics.LastSuccessAt == nil || r.Timestamp.After(*metrics.LastSuccessAt) {
				t := r.Timestamp
				metrics.LastSuccessAt = &t
			}
		} else {
			metrics.FailureCount++
			if metrics.LastFailureAt == nil || r.Timestamp.After(*metrics.LastFailureAt) {
				t := r.Timestamp
				metrics.LastFailureAt = &t
			}
		}
	}

	// 重建滑动窗口（只从最近 15 分钟的记录中取最近 windowSize 条）
	// 避免历史失败记录导致渠道长期处于不健康状态
	windowCutoff := time.Now().Add(-15 * time.Minute)
	for _, metrics := range m.keyMetrics {
		// 加载完成后同步执行 24h/数量上限清理并收缩数组，
		// 避免持久化中的高流量 Key 一启动就占满内存历史。
		m.cleanupHistoryLocked(metrics)
		metrics.recentResults = make([]bool, 0, m.windowSize)
		// 从末尾收集窗口大小的近期结果，再恢复原记录顺序。
		for i := len(metrics.requestHistory) - 1; i >= 0 && len(metrics.recentResults) < m.windowSize; i-- {
			record := metrics.requestHistory[i]
			if record.Timestamp.After(windowCutoff) {
				metrics.recentResults = append(metrics.recentResults, record.Success)
			}
		}
		slices.Reverse(metrics.recentResults)
	}

	return nil
}

// getOrCreateKeyLocked 获取或创建 Key 指标（用于加载时，已知 metricsKey 和 keyMask）
func (m *MetricsManager) getOrCreateKeyLocked(baseURL, metricsKey, keyMask string) *KeyMetrics {
	if metrics, exists := m.keyMetrics[metricsKey]; exists {
		return metrics
	}
	metrics := &KeyMetrics{
		MetricsKey:        metricsKey,
		BaseURL:           baseURL,
		KeyMask:           keyMask,
		recentResults:     make([]bool, 0, m.windowSize),
		pendingHistoryIdx: make(map[uint64]int),
	}
	m.keyMetrics[metricsKey] = metrics
	return metrics
}

// generateMetricsKey 生成指标键 hash(baseURL + apiKey + channelIndex)（内部使用）
func generateMetricsKey(baseURL, apiKey string, channelIndex int) string {
	var stack [256]byte
	buf := stack[:0]
	need := len(baseURL) + len(apiKey) + 24
	if need > len(stack) {
		buf = make([]byte, 0, need)
	}
	buf = append(buf, baseURL...)
	buf = append(buf, '|')
	buf = append(buf, apiKey...)
	if channelIndex != 0 {
		// 索引 0 保持不含渠道索引的键格式，与已落盘的指标键一致；其他索引必须隔离。
		buf = append(buf, '|')
		buf = strconv.AppendInt(buf, int64(channelIndex), 10)
	}
	sum := sha256.Sum256(buf)
	var hexBuf [16]byte
	hex.Encode(hexBuf[:], sum[:8])
	return string(hexBuf[:])
}

// lookupKeyLocked 在持有 RLock 或 Lock 时查找已有 Key 指标；热路径命中 keyByTuple 零 SHA-256。
func (m *MetricsManager) lookupKeyLocked(baseURL, apiKey string, channelIndex int) *KeyMetrics {
	if metrics, exists := m.keyByTuple[keyLookup{baseURL: baseURL, apiKey: apiKey, channelIndex: channelIndex}]; exists {
		return metrics
	}
	return m.keyMetrics[generateMetricsKey(baseURL, apiKey, channelIndex)]
}

// getOrCreateKey 获取或创建 Key 指标（需持有 m.mu.Lock）。
func (m *MetricsManager) getOrCreateKey(baseURL, apiKey string, channelIndex int) *KeyMetrics {
	tuple := keyLookup{baseURL: baseURL, apiKey: apiKey, channelIndex: channelIndex}
	if metrics, exists := m.keyByTuple[tuple]; exists {
		return metrics
	}
	metricsKey := generateMetricsKey(baseURL, apiKey, channelIndex)
	if metrics, exists := m.keyMetrics[metricsKey]; exists {
		m.keyByTuple[tuple] = metrics
		return metrics
	}
	metrics := m.getOrCreateKeyLocked(baseURL, metricsKey, codec.MaskAPIKey(apiKey))
	m.keyByTuple[tuple] = metrics
	return metrics
}
