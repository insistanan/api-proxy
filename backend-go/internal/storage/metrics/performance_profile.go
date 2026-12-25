// 渠道性能画像：采样、评分、健康分与生命周期回收。

package metrics

import (
	"crypto/sha256"
	"encoding/hex"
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

func (pm *ProfileManager) updateProfileLockedWithActiveDec(profile *PerformanceProfile, snapshot *PerformanceSnapshot, outcome RequestOutcome, now time.Time, decActive bool) {
	profile.mu.Lock()
	defer profile.mu.Unlock()

	if decActive && profile.ActiveRequests > 0 {
		profile.ActiveRequests--
	}

	// 更新 TPS（通过 tpsHead 滑动，必要时再原地压实，避免持续重分配）
	profile.tpsTimestamps = append(profile.tpsTimestamps, now)
	cutoff := now.Add(-1 * time.Minute)
	validIdx := profile.tpsHead
	for validIdx < len(profile.tpsTimestamps) && !profile.tpsTimestamps[validIdx].After(cutoff) {
		validIdx++
	}
	profile.tpsHead = validIdx
	if profile.tpsHead >= 64 && profile.tpsHead*2 >= len(profile.tpsTimestamps) {
		n := copy(profile.tpsTimestamps, profile.tpsTimestamps[profile.tpsHead:])
		clear(profile.tpsTimestamps[n:])
		profile.tpsTimestamps = profile.tpsTimestamps[:n]
		profile.tpsHead = 0
	}
	activeTPS := profile.tpsTimestamps[profile.tpsHead:]

	// 计算 TPS
	if len(activeTPS) > 0 {
		duration := now.Sub(activeTPS[0]).Seconds()
		if duration > 0 {
			tps := float64(len(activeTPS)) / duration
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
		// 更新成功率（最近100次，环形覆写 + 增量失败计数）
		if !profile.recentInit {
			profile.recentFailures = countFailures(profile.recentResults)
			profile.recentPos = 0
			profile.recentInit = true
		}
		if len(profile.recentResults) < 100 {
			profile.recentResults = append(profile.recentResults, snapshot.Success)
			if !snapshot.Success {
				profile.recentFailures++
			}
		} else {
			old := profile.recentResults[profile.recentPos]
			profile.recentResults[profile.recentPos] = snapshot.Success
			profile.recentPos++
			if profile.recentPos >= 100 {
				profile.recentPos = 0
			}
			if !old {
				profile.recentFailures--
			}
			if !snapshot.Success {
				profile.recentFailures++
			}
		}
		recentSuccessCount := len(profile.recentResults) - profile.recentFailures
		profile.RecentSuccessRate = float64(recentSuccessCount) / float64(len(profile.recentResults)) * 100
	}

	maxSamples := profile.sampleWindowSize
	if maxSamples <= 0 {
		maxSamples = 1000
	}

	// 更新延迟指标（只记录成功的请求）
	if outcome == RequestOutcomeSuccess {
		// TTFB
		if snapshot.TTFBMs > 0 {
			profile.ttfbSamples, profile.ttfbPos, profile.ttfbSum, profile.ttfbInit = pushRingSample(
				profile.ttfbSamples, profile.ttfbPos, profile.ttfbSum, profile.ttfbInit, snapshot.TTFBMs, maxSamples,
			)
			profile.AvgTTFB = profile.ttfbSum / float64(len(profile.ttfbSamples))
		}

		if snapshot.TotalDurationMs > 0 {
			profile.responseTimeSamples, profile.respPos, profile.respSum, profile.respInit = pushRingSample(
				profile.responseTimeSamples, profile.respPos, profile.respSum, profile.respInit, snapshot.TotalDurationMs, maxSamples,
			)
			profile.AvgResponseTime = profile.respSum / float64(len(profile.responseTimeSamples))
			profile.latencyDirty = true
		}

		if snapshot.TokenSpeed > 0 {
			profile.pushTokenSpeedLocked(snapshot.TokenSpeed, maxSamples)
		}
	}
}

func pushRingSample(samples []float64, pos int, sum float64, initialized bool, value float64, maxSamples int) ([]float64, int, float64, bool) {
	if !initialized {
		sum = 0
		for _, v := range samples {
			sum += v
		}
		pos = 0
		initialized = true
	}
	if len(samples) < maxSamples {
		samples = append(samples, value)
		sum += value
		return samples, pos, sum, initialized
	}
	if pos >= len(samples) {
		pos = 0
	}
	old := samples[pos]
	samples[pos] = value
	pos++
	if pos >= len(samples) {
		pos = 0
		// 每满一圈重算一次累计和，防止长时间运行浮点误差漂移。
		sum = 0
		for _, v := range samples {
			sum += v
		}
	} else {
		sum += value - old
	}
	return samples, pos, sum, initialized
}

func (p *PerformanceProfile) pushTokenSpeedLocked(value float64, maxSamples int) {
	if !p.speedInit {
		p.speedSum = 0
		if len(p.tokenSpeedSamples) > 0 {
			minV, maxV := p.tokenSpeedSamples[0], p.tokenSpeedSamples[0]
			for _, v := range p.tokenSpeedSamples {
				p.speedSum += v
				if v < minV {
					minV = v
				}
				if v > maxV {
					maxV = v
				}
			}
			p.MinTokenSpeed, p.MaxTokenSpeed = minV, maxV
		}
		p.speedPos = 0
		p.speedInit = true
	}
	if len(p.tokenSpeedSamples) < maxSamples {
		p.tokenSpeedSamples = append(p.tokenSpeedSamples, value)
		p.speedSum += value
		if len(p.tokenSpeedSamples) == 1 {
			p.MinTokenSpeed, p.MaxTokenSpeed = value, value
		} else {
			if value < p.MinTokenSpeed {
				p.MinTokenSpeed = value
			}
			if value > p.MaxTokenSpeed {
				p.MaxTokenSpeed = value
			}
		}
		p.AvgTokenSpeed = p.speedSum / float64(len(p.tokenSpeedSamples))
		return
	}
	if p.speedPos >= len(p.tokenSpeedSamples) {
		p.speedPos = 0
	}
	old := p.tokenSpeedSamples[p.speedPos]
	p.tokenSpeedSamples[p.speedPos] = value
	p.speedPos++
	if p.speedPos >= len(p.tokenSpeedSamples) {
		p.speedPos = 0
		sum := 0.0
		for _, v := range p.tokenSpeedSamples {
			sum += v
		}
		p.speedSum = sum
	} else {
		p.speedSum += value - old
	}
	if value < p.MinTokenSpeed {
		p.MinTokenSpeed = value
	} else if old <= p.MinTokenSpeed {
		p.MinTokenSpeed = slices.Min(p.tokenSpeedSamples)
	}
	if value > p.MaxTokenSpeed {
		p.MaxTokenSpeed = value
	} else if old >= p.MaxTokenSpeed {
		p.MaxTokenSpeed = slices.Max(p.tokenSpeedSamples)
	}
	p.AvgTokenSpeed = p.speedSum / float64(len(p.tokenSpeedSamples))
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

	profile.refreshLatencyPercentilesLocked()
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

const maxProfiles = 4096
const profileIdleTTL = 24 * time.Hour

// ProfileIdentity 的数组下标仅供展示，身份由协议和稳定渠道 ID 决定。
type ProfileIdentity struct {
	Kind  string
	ID    string
	Index int
}

func isSimpleJSONString(s string) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b < 0x20 || b >= 0x7f || b == '"' || b == '\\' || b == '<' || b == '>' || b == '&' {
			return false
		}
	}
	return true
}

func appendSimpleJSONStringArray(dst []byte, items []string) ([]byte, bool) {
	dst = append(dst, '[')
	for i, item := range items {
		if !isSimpleJSONString(item) {
			return nil, false
		}
		if i > 0 {
			dst = append(dst, ',')
		}
		dst = append(dst, '"')
		dst = append(dst, item...)
		dst = append(dst, '"')
	}
	dst = append(dst, ']')
	return dst, true
}

func ProfileCredentials(keys []string) string {
	var encoded []byte
	var stack [256]byte
	switch len(keys) {
	case 0:
		if keys == nil {
			encoded = []byte("null")
		} else {
			encoded = []byte("[]")
		}
	case 1:
		if buf, ok := appendSimpleJSONStringArray(stack[:0], keys); ok {
			encoded = buf
		} else {
			encoded = codec.MustMarshal(keys)
		}
	default:
		ordered := keys
		if !slices.IsSorted(keys) {
			ordered = slices.Clone(keys)
			slices.Sort(ordered)
		}
		if buf, ok := appendSimpleJSONStringArray(stack[:0], ordered); ok {
			encoded = buf
		} else {
			encoded = codec.MustMarshal(ordered)
		}
	}
	digest := sha256.Sum256(encoded)
	var hexBuf [64]byte
	hex.Encode(hexBuf[:], digest[:])
	return string(hexBuf[:])
}

func (pm *ProfileManager) SetIdentityValidator(valid func(ProfileIdentity, string, string) bool) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.validIdentity = valid
}

// 在途请求持有画像租约；只回收已空闲的画像，旧凭据仅保留摘要。
func (pm *ProfileManager) pruneLocked(now time.Time, makeRoom bool) {
	var oldestKey string
	var oldest time.Time
	for key, profile := range pm.profiles {
		profile.mu.RLock()
		active, last := profile.ActiveRequests, profile.lastUsed
		identity, baseURL, credentials := profile.Identity, profile.BaseURL, profile.credentialDigest
		profile.mu.RUnlock()
		if active != 0 {
			continue
		}
		if now.Sub(last) >= profileIdleTTL || pm.validIdentity != nil && !pm.validIdentity(identity, baseURL, credentials) {
			delete(pm.profiles, key)
			continue
		}
		if oldest.IsZero() || last.Before(oldest) {
			oldestKey, oldest = key, last
		}
	}
	if makeRoom && len(pm.profiles) >= maxProfiles && oldestKey != "" {
		delete(pm.profiles, oldestKey)
	}
}
