// 指标类型定义与指标管理器构造。

package metrics

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"slices"
	"strconv"
	"sync"
	"time"

	"insistanan/api-proxy/internal/protocol/codec"
)

const (
	// maxRequestHistoryPerKey 每个 Key 在内存中保留的最大请求记录数
	// 超过此限制时，自动截断最早的记录，防止高频调用导致 OOM。
	// 每条记录约 90 字节，5 千条已远超图表聚合（最多 24h 分桶）所需粒度。
	maxRequestHistoryPerKey = 5000
)

type RequestRecord struct {
	Timestamp                time.Time
	Success                  bool
	SkipCircuit              bool
	InputTokens              int64
	InputTotalTokens         int64
	OutputTokens             int64
	CacheCreationInputTokens int64
	CacheReadInputTokens     int64
	Model                    string
}

// KeyMetrics 单个 Key 的指标（绑定到 BaseURL + Key 组合）
type KeyMetrics struct {
	MetricsKey          string     `json:"metricsKey"`          // hash(baseURL + apiKey + channelIndex)
	BaseURL             string     `json:"baseUrl"`             // 用于显示
	KeyMask             string     `json:"keyMask"`             // 脱敏的 key（用于显示）
	RequestCount        int64      `json:"requestCount"`        // 总请求数
	SuccessCount        int64      `json:"successCount"`        // 成功数
	FailureCount        int64      `json:"failureCount"`        // 失败数
	ConsecutiveFailures int64      `json:"consecutiveFailures"` // 连续失败数
	ActiveRequests      int64      `json:"activeRequests"`      // 进行中的请求数
	LastSuccessAt       *time.Time `json:"lastSuccessAt,omitempty"`
	LastFailureAt       *time.Time `json:"lastFailureAt,omitempty"`
	CircuitBrokenAt     *time.Time `json:"circuitBrokenAt,omitempty"` // 熔断开始时间
	// 滑动窗口记录（最近 N 次请求的结果）
	recentResults []bool // true=success, false=failure
	// 带时间戳的请求记录（用于分时段统计，保留24小时）
	requestHistory []RequestRecord
	lastInversion  int // 最后一对逆序时间戳的右端下标，前缀淘汰后可恢复二分定位
	// 进行中请求在 requestHistory 中的索引（用于“连接即计数”，结束后回写成功/失败与 token）
	pendingHistoryIdx map[uint64]int
}

// TimeWindowStats 分时段统计
type TimeWindowStats struct {
	RequestCount int64   `json:"requestCount"`
	SuccessCount int64   `json:"successCount"`
	FailureCount int64   `json:"failureCount"`
	SuccessRate  float64 `json:"successRate"`
	// Token 统计（按时间窗口聚合）
	InputTokens         int64 `json:"inputTokens,omitempty"`
	OutputTokens        int64 `json:"outputTokens,omitempty"`
	CacheCreationTokens int64 `json:"cacheCreationTokens,omitempty"`
	CacheReadTokens     int64 `json:"cacheReadTokens,omitempty"`
	// CacheHitRate 缓存命中率（Token 口径），范围 0-100
	// 定义：cacheReadTokens / TotalInputTokens * 100；TotalInputTokens 见
	// tokenusage.TotalInputTokens（兼容 input 含缓存总量与仅未缓存余量两种报法）。
	CacheHitRate float64 `json:"cacheHitRate"`
}

// keyLookup 是 (baseURL, apiKey, channelIndex) 的零分配内存查表键。
type keyLookup struct {
	baseURL      string
	apiKey       string
	channelIndex int
}

// MetricsManager 指标管理器
type MetricsManager struct {
	mu                  sync.RWMutex
	keyMetrics          map[string]*KeyMetrics    // key: hash(baseURL + apiKey + channelIndex)
	keyByTuple          map[keyLookup]*KeyMetrics // 热路径零分配索引，与 keyMetrics 共享 *KeyMetrics 指针
	windowSize          int                       // 滑动窗口大小
	failureThreshold    float64                   // 失败率阈值
	circuitRecoveryTime time.Duration             // 熔断恢复时间
	stopCh              chan struct{}             // 用于停止清理 goroutine
	doneCh              chan struct{}
	stopOnce            sync.Once
	nextRequestID       uint64 // 单进程递增请求ID（用于 pendingHistoryIdx）

	// circuitEnabledProvider 按入口协议读取熔断总开关；nil 视为启用。
	// 关闭时只停止"依据失败率剔除 Key/渠道"，失败统计照常记录。
	circuitEnabledProvider  func() bool
	cleanupIntervalProvider func() time.Duration

	// 持久化存储（可选）
	store   *SQLiteStore
	apiType string // "messages"、"responses"、"gemini" 或 "chat"
}

// PersistentRecord 持久化记录结构
type PersistentRecord struct {
	MetricsKey          string    // hash(baseURL + apiKey + channelIndex)
	BaseURL             string    // 上游 BaseURL
	KeyMask             string    // 脱敏的 API Key
	Timestamp           time.Time // 请求时间
	Model               string    // 请求的模型名称
	Success             bool      // 是否成功
	SkipCircuit         bool      // 仅保留统计，不回填熔断窗口
	InputTokens         int64     // 输入 Token 数
	InputTotalTokens    int64     // 包含缓存的输入总量
	OutputTokens        int64     // 输出 Token 数
	CacheCreationTokens int64     // 缓存创建 Token
	CacheReadTokens     int64     // 缓存读取 Token
	APIType             string    // "messages"、"responses"、"gemini" 或 "chat"
}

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
func NewMetricsManagerWithPersistence(windowSize int, failureThreshold float64, store *SQLiteStore, apiType string, cleanupInterval ...func() time.Duration) *MetricsManager {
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

	// 启动阶段尚未发布管理器。两段读取共享快照，任一失败都不发布部分统计。
	keys, err := m.store.loadKeyHistory(time.Now().Add(-24*time.Hour), m.apiType)
	if err != nil {
		return err
	}
	m.keyMetrics = keys

	// 重建滑动窗口（只从最近 15 分钟的记录中取最近 windowSize 条）
	// 避免历史失败记录导致渠道长期处于不健康状态
	windowCutoff := time.Now().Add(-15 * time.Minute)
	for _, metrics := range m.keyMetrics {
		// SQL 以秒为单位取数，内存按精确时间裁掉窗口边界。
		m.cleanupHistoryLocked(metrics)
		metrics.recentResults = make([]bool, 0, m.windowSize)
		// 从末尾收集窗口大小的近期结果，再恢复原记录顺序。
		for i := len(metrics.requestHistory) - 1; i >= 0 && len(metrics.recentResults) < m.windowSize; i-- {
			record := metrics.requestHistory[i]
			if !record.SkipCircuit && record.Timestamp.After(windowCutoff) {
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
