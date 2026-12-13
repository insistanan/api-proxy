package metrics

import (
	"log"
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

	// 原始采样数据（用于计算百分位；满窗后按环形游标原地覆写，避免切片搬移与重分配）
	ttfbSamples         []float64   // TTFB 采样（保留最近1000个）
	responseTimeSamples []float64   // 响应时间采样
	tokenSpeedSamples   []float64   // Token 速度采样
	tpsTimestamps       []time.Time // TPS 计算用的时间戳（最近1分钟）
	tpsHead             int
	recentResults       []bool // 最近100次请求结果（用于计算最近成功率）

	// 环形窗口游标与增量统计状态（惰性初始化，兼容测试直接填充切片）
	ttfbPos        int
	ttfbSum        float64
	ttfbInit       bool
	respPos        int
	respSum        float64
	respInit       bool
	latencyDirty   bool
	sortScratch    []float64
	speedPos       int
	speedSum       float64
	speedInit      bool
	recentPos      int
	recentFailures int
	recentInit     bool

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

// generateProfileKeyAndCreds 生成画像键与凭据摘要，避免创建画像时重复计算凭据哈希。
func generateProfileKeyAndCreds(baseURL string, apiKeys []string, model string, identity ProfileIdentity) (string, string) {
	creds := ProfileCredentials(apiKeys)
	parts := [5]string{identity.Kind, identity.ID, baseURL, normalizeModel(model), creds}
	var stack [512]byte
	if buf, ok := appendSimpleJSONStringArray(stack[:0], parts[:]); ok {
		return string(buf), creds
	}
	// 用 JSON 字符串数组编码，字段边界不会被 URL/模型中的分隔符混淆。
	return string(codec.MustMarshal(parts[:])), creds
}

// generateProfileKey 生成画像键（包含模型与渠道维度）
func generateProfileKey(baseURL string, apiKeys []string, model string, identity ProfileIdentity) string {
	key, _ := generateProfileKeyAndCreds(baseURL, apiKeys, model, identity)
	return key
}

// GetOrCreateProfile 获取或创建性能画像（模型级别）
func (pm *ProfileManager) GetOrCreateProfile(baseURL string, apiKeys []string, model string, identity ProfileIdentity) *PerformanceProfile {
	key, creds := generateProfileKeyAndCreds(baseURL, apiKeys, model, identity)

	pm.mu.RLock()
	profile, exists := pm.profiles[key]
	pm.mu.RUnlock()
	if exists {
		profile.mu.Lock()
		profile.lastUsed = time.Now()
		profile.ChannelIdx, profile.Identity = identity.Index, identity
		profile.mu.Unlock()
		return profile
	}

	pm.mu.Lock()
	defer pm.mu.Unlock()
	return pm.getOrCreateLocked(baseURL, creds, model, identity, key)
}

func (pm *ProfileManager) getOrCreateLocked(baseURL string, creds string, model string, identity ProfileIdentity, key string) *PerformanceProfile {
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
		lastUsed:         time.Now(),
		credentialDigest: creds,
		sampleWindowSize: 1000,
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
	if !p.latencyDirty {
		view := p.PerformanceSnapshotView
		p.mu.RUnlock()
		return view
	}
	p.mu.RUnlock()

	p.mu.Lock()
	p.refreshLatencyPercentilesLocked()
	view := p.PerformanceSnapshotView
	p.mu.Unlock()
	return view
}

func (p *PerformanceProfile) refreshLatencyPercentilesLocked() {
	if !p.latencyDirty {
		return
	}
	p.latencyDirty = false
	n := len(p.responseTimeSamples)
	if n == 0 {
		p.P50Latency, p.P95Latency, p.P99Latency = 0, 0, 0
		return
	}
	if cap(p.sortScratch) < n {
		p.sortScratch = make([]float64, n)
	}
	sorted := p.sortScratch[:n]
	copy(sorted, p.responseTimeSamples)
	slices.Sort(sorted)
	p.P50Latency = sorted[int(float64(n)*0.50)]
	p.P95Latency = sorted[int(float64(n)*0.95)]
	p.P99Latency = sorted[int(float64(n)*0.99)]
}

// StartRequest 开始追踪请求
func (pm *ProfileManager) StartRequest(baseURL string, apiKeys []string, model string, identity ProfileIdentity, requestID uint64) {
	key, creds := generateProfileKeyAndCreds(baseURL, apiKeys, model, identity)
	now := time.Now()

	pm.mu.Lock()
	profile := pm.getOrCreateLocked(baseURL, creds, model, identity, key)
	if profile == nil {
		pm.mu.Unlock()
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
		StartTime: now,
	}
	pm.mu.Unlock()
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

	// 在同一次加锁中递减活跃计数并更新性能画像
	pm.updateProfileLockedWithActiveDec(profile, snapshot, outcome, now, true)
}

// Stop 停止并等待后台评分退出；并发或重复调用共享同一次关闭。
func (pm *ProfileManager) Stop() {
	pm.stopOnce.Do(func() { close(pm.stopCh) })
	<-pm.doneCh
}
