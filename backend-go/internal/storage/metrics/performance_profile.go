package metrics

import (
	"log"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/protocol/codec"
)

// PerformanceProfile 渠道性能画像（模型级别）
type PerformanceProfile struct {
	mu sync.RWMutex
	PerformanceSnapshotView
	lastUsed           time.Time
	credentialDigest   string
	AvgErrorRecoveryMs float64 `json:"avgErrorRecoveryMs"`

	// 原始采样数据（用于计算百分位）
	ttfbSamples         []float64   // TTFB 采样（保留最近1000个）
	responseTimeSamples []float64   // 响应时间采样
	tokenSpeedSamples   []float64   // Token 速度采样
	tpsTimestamps       []time.Time // TPS 计算用的时间戳（最近1分钟）
	recentResults       []bool      // 最近100次请求结果（用于计算最近成功率）

	// 统计窗口
	sampleWindowSize int // 采样窗口大小（默认1000）
}

// PerformanceSnapshotView 是调度器和 API 报表读取画像时使用的只读快照。
type PerformanceSnapshotView struct {
	BaseURL           string
	Identity          ProfileIdentity
	Model             string
	ChannelIdx        int
	ActiveRequests    int64     `json:"activeRequests"`
	RecentTPS         float64   `json:"recentTps"`
	Peak1MinTPS       float64   `json:"peak1MinTps"`
	Peak5MinTPS       float64   `json:"peak5MinTps"`
	LastTPSUpdate     time.Time `json:"lastTpsUpdate"`
	AvgTTFB           float64   `json:"avgTtfb"`
	AvgResponseTime   float64   `json:"avgResponseTime"`
	P50Latency        float64   `json:"p50Latency"`
	P95Latency        float64   `json:"p95Latency"`
	P99Latency        float64   `json:"p99Latency"`
	AvgTokenSpeed     float64   `json:"avgTokenSpeed"`
	MinTokenSpeed     float64   `json:"minTokenSpeed"`
	MaxTokenSpeed     float64   `json:"maxTokenSpeed"`
	SuccessRate       float64   `json:"successRate"`
	RecentSuccessRate float64   `json:"recentSuccessRate"`
	HealthScore       float64   `json:"healthScore"`
	LastScoreUpdate   time.Time `json:"lastScoreUpdate"`
	PerformanceTier   string    `json:"performanceTier"`
}

// PerformanceSnapshot 性能快照（用于请求追踪）
type PerformanceSnapshot struct {
	profile         *PerformanceProfile
	RequestID       uint64
	StartTime       time.Time
	FirstByteTime   *time.Time // 首字节时间
	EndTime         *time.Time // 结束时间
	Success         bool
	OutputTokens    int64
	TotalDurationMs float64 // 总耗时
	TTFBMs          float64 // 首字节耗时
	TokenSpeed      float64 // token/s
}

// ProfileManager 性能画像管理器
type ProfileManager struct {
	mu       sync.RWMutex
	profiles map[string]*PerformanceProfile // key: hash(baseURL + sorted(apiKeys) + model)

	// 追踪进行中的请求
	activeSnapshots map[uint64]*PerformanceSnapshot

	// 后台更新任务
	stopCh          chan struct{}
	doneCh          chan struct{}
	stopOnce        sync.Once
	updateInterval  func() time.Duration
	validIdentity   func(ProfileIdentity, string, string) bool
	droppedProfiles uint64
}

// NewProfileManager 创建性能画像管理器
func NewProfileManager(updateInterval ...func() time.Duration) *ProfileManager {
	interval := func() time.Duration { return 30 * time.Second }
	if len(updateInterval) > 0 && updateInterval[0] != nil {
		interval = updateInterval[0]
	}
	pm := &ProfileManager{
		profiles:        make(map[string]*PerformanceProfile),
		activeSnapshots: make(map[uint64]*PerformanceSnapshot),
		stopCh:          make(chan struct{}),
		doneCh:          make(chan struct{}),
		updateInterval:  interval,
	}

	// 启动后台评分更新任务
	go pm.backgroundScoreUpdater()

	return pm
}

// normalizeModel 规范化模型名，是性能画像 key 的唯一归一化入口。
// 目前只去首尾空白：模型名按客户端发来的原样参与画像归并，不做后缀截断。
func normalizeModel(model string) string {
	return strings.TrimSpace(model)
}

// generateProfileKey 生成画像键（包含模型与渠道维度）
func generateProfileKey(baseURL string, apiKeys []string, model string, identity ProfileIdentity) string {
	// 用 JSON 字符串数组编码，字段边界不会被 URL/模型中的分隔符混淆。
	return string(codec.MustMarshal([]string{identity.Kind, identity.ID, baseURL, normalizeModel(model), ProfileCredentials(apiKeys)}))
}

// GetOrCreateProfile 获取或创建性能画像（模型级别）
func (pm *ProfileManager) GetOrCreateProfile(baseURL string, apiKeys []string, model string, identity ProfileIdentity) *PerformanceProfile {
	key := generateProfileKey(baseURL, apiKeys, model, identity)

	pm.mu.Lock()
	defer pm.mu.Unlock()
	return pm.getOrCreateLocked(baseURL, apiKeys, model, identity, key)
}

func (pm *ProfileManager) getOrCreateLocked(baseURL string, apiKeys []string, model string, identity ProfileIdentity, key string) *PerformanceProfile {

	if profile, exists := pm.profiles[key]; exists {
		profile.mu.Lock()
		profile.lastUsed = time.Now()
		profile.ChannelIdx, profile.Identity = identity.Index, identity
		profile.mu.Unlock()
		return profile
	}
	if len(pm.profiles) >= maxProfiles {
		pm.pruneLocked(time.Now(), true)
	}
	if len(pm.profiles) >= maxProfiles {
		pm.droppedProfiles++
		if pm.droppedProfiles&(pm.droppedProfiles-1) == 0 {
			log.Printf("[Metrics-Profile] 所有画像均在使用，已跳过 %d 个新画像采样", pm.droppedProfiles)
		}
		return nil
	}

	normalizedModel := normalizeModel(model)

	profile := &PerformanceProfile{
		PerformanceSnapshotView: PerformanceSnapshotView{
			BaseURL: baseURL, Model: normalizedModel, Identity: identity, ChannelIdx: identity.Index,
			HealthScore: 80, PerformanceTier: "A", SuccessRate: 100, RecentSuccessRate: 100,
		},
		lastUsed:            time.Now(),
		credentialDigest:    ProfileCredentials(apiKeys),
		sampleWindowSize:    1000,
		ttfbSamples:         make([]float64, 0, 1000),
		responseTimeSamples: make([]float64, 0, 1000),
		tokenSpeedSamples:   make([]float64, 0, 1000),
		tpsTimestamps:       make([]time.Time, 0, 100),
		recentResults:       make([]bool, 0, 100),
	}

	pm.profiles[key] = profile
	return profile
}

// GetProfile 获取已存在的性能画像（不创建）
func (pm *ProfileManager) GetProfile(baseURL string, apiKeys []string, model string, identity ProfileIdentity) *PerformanceProfile {
	key := generateProfileKey(baseURL, apiKeys, model, identity)

	pm.mu.RLock()
	defer pm.mu.RUnlock()

	return pm.profiles[key]
}

// RequestOutcome 表示请求结束时对画像的统计口径。
type RequestOutcome int

const (
	RequestOutcomeFailure RequestOutcome = iota
	RequestOutcomeSuccess
	RequestOutcomeNeutral
)

// GetAllProfileSnapshots 获取所有画像的只读快照。
func (pm *ProfileManager) GetAllProfileSnapshots() []PerformanceSnapshotView {
	pm.mu.RLock()
	profiles := make([]*PerformanceProfile, 0, len(pm.profiles))
	for _, p := range pm.profiles {
		profiles = append(profiles, p)
	}
	pm.mu.RUnlock()

	snapshots := make([]PerformanceSnapshotView, 0, len(profiles))
	for _, p := range profiles {
		snapshots = append(snapshots, p.Snapshot())
	}
	return snapshots
}

// Snapshot 返回当前画像的线程安全只读副本。
func (p *PerformanceProfile) Snapshot() PerformanceSnapshotView {
	if p == nil {
		return PerformanceSnapshotView{}
	}
	p.mu.RLock()
	defer p.mu.RUnlock()

	return p.PerformanceSnapshotView
}

// StartRequest 开始追踪请求
func (pm *ProfileManager) StartRequest(baseURL string, apiKeys []string, model string, identity ProfileIdentity, requestID uint64) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	profile := pm.getOrCreateLocked(baseURL, apiKeys, model, identity, generateProfileKey(baseURL, apiKeys, model, identity))
	if profile == nil {
		return
	}

	// 增加活跃计数
	profile.mu.Lock()
	profile.ActiveRequests++
	profile.mu.Unlock()

	// 创建快照
	pm.activeSnapshots[requestID] = &PerformanceSnapshot{
		profile:   profile,
		RequestID: requestID,
		StartTime: time.Now(),
	}
}

// RecordFirstByte 记录首字节时间
func (pm *ProfileManager) RecordFirstByte(requestID uint64) {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	snapshot, exists := pm.activeSnapshots[requestID]
	if !exists {
		return
	}

	now := time.Now()
	snapshot.FirstByteTime = &now
	snapshot.TTFBMs = float64(now.Sub(snapshot.StartTime).Milliseconds())
}

// EndRequest 结束请求追踪
func (pm *ProfileManager) EndRequest(requestID uint64, success bool, outputTokens int64) {
	outcome := RequestOutcomeFailure
	if success {
		outcome = RequestOutcomeSuccess
	}
	pm.EndRequestWithOutcome(requestID, outcome, outputTokens)
}

// EndRequestNeutral 结束请求但不计入成功率，适用于客户端取消等非上游质量事件。
func (pm *ProfileManager) EndRequestNeutral(requestID uint64) {
	pm.EndRequestWithOutcome(requestID, RequestOutcomeNeutral, 0)
}

// EndRequestWithOutcome 结束请求追踪并按指定口径更新画像。
func (pm *ProfileManager) EndRequestWithOutcome(requestID uint64, outcome RequestOutcome, outputTokens int64) {
	pm.mu.Lock()
	snapshot, exists := pm.activeSnapshots[requestID]
	if exists {
		delete(pm.activeSnapshots, requestID)
	}
	pm.mu.Unlock()

	if !exists {
		return
	}
	profile := snapshot.profile

	// 减少活跃计数
	profile.mu.Lock()
	if profile.ActiveRequests > 0 {
		profile.ActiveRequests--
	}
	profile.mu.Unlock()

	// 完善快照数据
	now := time.Now()
	snapshot.EndTime = &now
	snapshot.Success = outcome == RequestOutcomeSuccess
	snapshot.OutputTokens = outputTokens
	snapshot.TotalDurationMs = float64(now.Sub(snapshot.StartTime).Milliseconds())

	// 计算 token 生成速度
	if outcome == RequestOutcomeSuccess && outputTokens > 0 && snapshot.TotalDurationMs > 0 {
		durationSec := snapshot.TotalDurationMs / 1000.0
		snapshot.TokenSpeed = float64(outputTokens) / durationSec
	}

	// 更新性能画像
	pm.updateProfileWithSnapshot(profile, snapshot, outcome)
}

// updateProfileWithSnapshot 用快照数据更新画像
func (pm *ProfileManager) updateProfileWithSnapshot(profile *PerformanceProfile, snapshot *PerformanceSnapshot, outcome RequestOutcome) {
	profile.mu.Lock()
	defer profile.mu.Unlock()

	now := time.Now()

	// 更新 TPS
	profile.tpsTimestamps = append(profile.tpsTimestamps, now)
	// 只保留最近1分钟的时间戳
	cutoff := now.Add(-1 * time.Minute)
	validIdx := 0
	for i, ts := range profile.tpsTimestamps {
		if ts.After(cutoff) {
			validIdx = i
			break
		}
	}
	profile.tpsTimestamps = profile.tpsTimestamps[validIdx:]

	// 计算 TPS
	if len(profile.tpsTimestamps) > 0 {
		duration := now.Sub(profile.tpsTimestamps[0]).Seconds()
		if duration > 0 {
			tps := float64(len(profile.tpsTimestamps)) / duration
			profile.RecentTPS = tps
			profile.LastTPSUpdate = now

			// 更新峰值
			if tps > profile.Peak1MinTPS {
				profile.Peak1MinTPS = tps
			}
			if tps > profile.Peak5MinTPS {
				profile.Peak5MinTPS = tps
			}
		}
	}

	if outcome != RequestOutcomeNeutral {
		// 更新成功率（最近100次）
		profile.recentResults = append(profile.recentResults, snapshot.Success)
		if len(profile.recentResults) > 100 {
			profile.recentResults = profile.recentResults[1:]
		}
		recentSuccessCount := 0
		for _, r := range profile.recentResults {
			if r {
				recentSuccessCount++
			}
		}
		profile.RecentSuccessRate = float64(recentSuccessCount) / float64(len(profile.recentResults)) * 100
	}

	// 更新延迟指标（只记录成功的请求）
	if outcome == RequestOutcomeSuccess {
		// TTFB
		if snapshot.TTFBMs > 0 {
			profile.ttfbSamples = appendProfileSample(profile.ttfbSamples, snapshot.TTFBMs, profile.sampleWindowSize)
			profile.AvgTTFB = calculateAverage(profile.ttfbSamples)
		}

		if snapshot.TotalDurationMs > 0 {
			profile.responseTimeSamples = appendProfileSample(profile.responseTimeSamples, snapshot.TotalDurationMs, profile.sampleWindowSize)
			profile.AvgResponseTime = calculateAverage(profile.responseTimeSamples)
			profile.P50Latency, profile.P95Latency, profile.P99Latency = latencyPercentiles(profile.responseTimeSamples)
		}

		if snapshot.TokenSpeed > 0 {
			profile.tokenSpeedSamples = appendProfileSample(profile.tokenSpeedSamples, snapshot.TokenSpeed, profile.sampleWindowSize)
			profile.AvgTokenSpeed = calculateAverage(profile.tokenSpeedSamples)
			profile.MinTokenSpeed = slices.Min(profile.tokenSpeedSamples)
			profile.MaxTokenSpeed = slices.Max(profile.tokenSpeedSamples)
		}
	}
}

// backgroundScoreUpdater 后台定期更新健康评分
func (pm *ProfileManager) backgroundScoreUpdater() {
	defer close(pm.doneCh)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	lastUpdate := time.Now()

	for {
		select {
		case <-pm.stopCh:
			return
		case now := <-ticker.C:
			if now.Sub(lastUpdate) >= pm.updateInterval() {
				pm.updateAllScores()
				lastUpdate = now
			}
		}
	}
}

// updateAllScores 更新所有渠道的健康评分
func (pm *ProfileManager) updateAllScores() {
	pm.mu.Lock()
	pm.pruneLocked(time.Now(), false)
	profiles := make([]*PerformanceProfile, 0, len(pm.profiles))
	for _, p := range pm.profiles {
		profiles = append(profiles, p)
	}
	pm.mu.Unlock()

	for _, profile := range profiles {
		pm.calculateHealthScore(profile)
	}
}

// calculateHealthScore 计算健康评分（0-100）
func (pm *ProfileManager) calculateHealthScore(profile *PerformanceProfile) {
	profile.mu.Lock()
	defer profile.mu.Unlock()

	now := time.Now()

	// 成功率 40%，延迟 30%，生成速度与吞吐量各 15%；无样本时给中性分。
	// 保持延迟子项先相加的顺序，避免改变浮点舍入。
	score := profile.RecentSuccessRate*0.4 +
		(latencyScore(profile.AvgTTFB, 500, 1000, 2000) + latencyScore(profile.P95Latency, 2000, 5000, 10000)) +
		throughputScore(profile.AvgTokenSpeed, 10, 30, 50) +
		throughputScore(profile.RecentTPS, 1, 5, 10)

	// 惩罚因子：活跃请求过多时降分
	if profile.ActiveRequests > 20 {
		overloadPenalty := math.Min(20.0, float64(profile.ActiveRequests-20)*0.5)
		score -= overloadPenalty
	}

	// 确保分数在 0-100 范围内
	score = math.Max(0, math.Min(100, score))

	profile.HealthScore = score
	profile.LastScoreUpdate = now

	// 自动分级
	profile.PerformanceTier = calculateTierFromScore(score)
}

func latencyScore(value, low, middle, high float64) float64 {
	switch {
	case !(value > 0):
		return 10
	case value < low:
		return 15
	case value < middle:
		return 15 - (value-low)/(middle-low)*5
	case value < high:
		return 10 - (value-middle)/(high-middle)*5
	default:
		return math.Max(0, 5-(value-high)/(high-middle))
	}
}

func throughputScore(value, low, middle, high float64) float64 {
	switch {
	case !(value > 0):
		return 8
	case value >= high:
		return 15
	case value >= middle:
		return 10 + (value-middle)/(high-middle)*5
	case value >= low:
		return 5 + (value-low)/(middle-low)*5
	default:
		return value / low * 5
	}
}

func calculateTierFromScore(score float64) string {
	switch {
	case score >= 90:
		return "S"
	case score >= 75:
		return "A"
	case score >= 60:
		return "B"
	case score >= 40:
		return "C"
	default:
		return "D"
	}
}

// Stop 停止并等待后台评分退出；并发或重复调用共享同一次关闭。
func (pm *ProfileManager) Stop() {
	pm.stopOnce.Do(func() { close(pm.stopCh) })
	<-pm.doneCh
}

// ============== 统计辅助函数 ==============

func calculateAverage(samples []float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range samples {
		sum += v
	}
	return sum / float64(len(samples))
}

func appendProfileSample(samples []float64, value float64, maximum int) []float64 {
	samples = append(samples, value)
	if len(samples) > maximum {
		samples = samples[1:]
	}
	return samples
}

// latencyPercentiles 共用一份排序副本，不改变按请求时间排列的采样窗口。
func latencyPercentiles(samples []float64) (p50, p95, p99 float64) {
	if len(samples) == 0 {
		return 0, 0, 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	return sorted[int(float64(len(sorted))*0.50)],
		sorted[int(float64(len(sorted))*0.95)],
		sorted[int(float64(len(sorted))*0.99)]
}
