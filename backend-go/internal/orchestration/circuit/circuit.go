// Package circuit 实现渠道级三态熔断器（Closed / Open / HalfOpen）。
//
// 状态转换规则：
//   - Closed：正常放行；连续失败达到阈值，或累计请求达到最小样本后错误率达到阈值，转 Open。
//   - Open：拒绝所有请求；冷却时间到期后惰性转 HalfOpen（无后台定时器，在被查询时转换）。
//   - HalfOpen：限量放行探测请求（默认同时 1 个）；探测连续成功达到阈值转 Closed，
//     任一探测失败立即回 Open 重新计时。
//
// 与 Key 级滑动窗口熔断（metrics.MetricsManager.ShouldSuspendKey）正交：
// 本包按 (kind, channelIndex) 组织，粒度是"渠道"；Key 级判断的是渠道内单个密钥。
// 状态仅存内存，进程重启即清零；持久层只存展示用的健康度镜像。
package circuit

import (
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// State 熔断器状态。
type State string

const (
	StateClosed   State = "closed"
	StateOpen     State = "open"
	StateHalfOpen State = "half_open"
)

const (
	stateClosedCode int32 = iota
	stateOpenCode
	stateHalfOpenCode
)

// Config 熔断器阈值配置。零值字段回落 DefaultConfig 对应项。
type Config struct {
	FailureThreshold   int           // 连续失败多少次转 Open
	ErrorRateThreshold float64       // 错误率阈值（0-1）
	MinRequests        int           // 计算错误率前的最小累计请求数
	Cooldown           time.Duration // 首次 Open 冷却时长，到期后转 HalfOpen
	MaxCooldown        time.Duration // 渐进式冷却上限（HalfOpen 探测连续失败时指数退避至此上限）
	SuccessThreshold   int           // HalfOpen 连续成功多少次转 Closed
	FailureMergeWindow time.Duration // 连续失败合并窗口（窗口内的突发连续失败合并为 1 次；<0 禁用）
}

// DefaultConfig 返回默认配置。
//
// 阈值刻意放得比"看起来合理"更宽松：上游本身不稳定时，连续几次抖动不应
// 直接把整个渠道踢出调度，否则用户只能频繁手动恢复。
func DefaultConfig() Config {
	return Config{
		FailureThreshold:   8,
		ErrorRateThreshold: 0.85,
		MinRequests:        20,
		Cooldown:           15 * time.Second,
		MaxCooldown:        120 * time.Second,
		SuccessThreshold:   3,
		FailureMergeWindow: 2 * time.Second,
	}
}

func (c Config) withDefaults() Config {
	defaults := DefaultConfig()
	if c.FailureThreshold <= 0 {
		c.FailureThreshold = defaults.FailureThreshold
	}
	if c.ErrorRateThreshold <= 0 || c.ErrorRateThreshold > 1 {
		c.ErrorRateThreshold = defaults.ErrorRateThreshold
	}
	if c.MinRequests <= 0 {
		c.MinRequests = defaults.MinRequests
	}
	if c.Cooldown <= 0 {
		c.Cooldown = defaults.Cooldown
	}
	if c.MaxCooldown <= 0 {
		if c.Cooldown > defaults.MaxCooldown {
			c.MaxCooldown = c.Cooldown
		} else {
			c.MaxCooldown = defaults.MaxCooldown
		}
	}
	if c.SuccessThreshold <= 0 {
		c.SuccessThreshold = defaults.SuccessThreshold
	}
	if c.FailureMergeWindow == 0 {
		c.FailureMergeWindow = defaults.FailureMergeWindow
	}
	return c
}

// Breaker 单个渠道的熔断器。所有方法并发安全。
type Breaker struct {
	mu sync.Mutex

	config Config

	state                State
	consecutiveFailures  int
	consecutiveSuccesses int
	totalRequests        int
	failedRequests       int
	lastOpenedAt         time.Time
	lastFailureAt        time.Time     // 上一次失败发生的时间（用于失败合并窗口）
	currentCooldown      time.Duration // 当前冷却时长（渐进式退避）
	halfOpenInFlight     int           // HalfOpen 状态下在途探测请求数

	// generation 状态代次：Reset / 重新 Open→HalfOpen 时递增。
	// Allow 占用探测名额时返回当时的代次；记账携带代次且不匹配时忽略，
	// 防止迟到结果释放新许可的探测名额。
	generation uint64

	// Closed 状态原子快路径镜像：所有修改均在 b.mu 下同步更新，
	// 让常态 Closed 下的 Peek / Allow / RecordNeutral 避免拿锁与 time.Now()。
	atomicState atomic.Int32
	atomicGen   atomic.Uint64
}

// NewBreaker 创建熔断器。config 零值字段回落默认值。
func NewBreaker(config Config) *Breaker {
	cfg := config.withDefaults()
	return &Breaker{
		config:          cfg,
		state:           StateClosed,
		currentCooldown: cfg.Cooldown,
	}
}

// AllowResult 描述一次放行判定。
type AllowResult struct {
	// Allowed 是否允许本次请求通过。
	Allowed bool
	// Probe 表示本次请求是否占用 HalfOpen 探测名额。
	// 调用方必须在请求结束后调用 RecordSuccess / RecordFailure / RecordNeutral
	// 之一释放名额（Allowed && Probe 时）。
	Probe bool
	// State 判定时的熔断器状态。
	State State
	// Generation 判定时的状态代次。占用探测名额（Probe）时，记账必须携带
	// 同一代次；不匹配的记账被忽略，避免迟到结果释放新许可的名额。
	Generation uint64
}

// Allow 判定是否放行一次请求。Open 且冷却到期时惰性转 HalfOpen。
func (b *Breaker) Allow() AllowResult {
	if g1 := b.atomicGen.Load(); b.atomicState.Load() == stateClosedCode && b.atomicGen.Load() == g1 {
		return AllowResult{Allowed: true, State: StateClosed, Generation: g1}
	}
	return b.admit(regularAdmission)
}

// AllowFallbackProbe 在所有渠道均处于 Open 状态时用于兜底探测：
// 即使仍在冷却期内也放行至多 1 个在途探测请求，避免局部网络恢复后所有请求持续被直接拒绝。
func (b *Breaker) AllowFallbackProbe() AllowResult {
	return b.admit(fallbackAdmission)
}

type admissionMode uint8

const (
	peekAdmission admissionMode = iota
	regularAdmission
	fallbackAdmission
)

func (b *Breaker) admit(mode admissionMode) AllowResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == StateOpen {
		b.lazyTransitionLocked(time.Now())
	}
	result := AllowResult{State: b.state}
	switch b.state {
	case StateOpen:
		result.Allowed = mode == fallbackAdmission && b.halfOpenInFlight < 1
	case StateHalfOpen:
		result.Allowed = b.halfOpenInFlight < 1
	default:
		result.Allowed = true
	}
	if mode != peekAdmission {
		result.Generation = b.generation
		if result.Allowed && (b.state == StateOpen || b.state == StateHalfOpen) {
			b.halfOpenInFlight++
			result.Probe = true
		}
	}
	return result
}

// RemainingCooldown 返回当前剩余冷却时间；非 Open 状态或已到期返回 0。
func (b *Breaker) RemainingCooldown() time.Duration {
	if b.atomicState.Load() != stateOpenCode {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.state == StateOpen {
		b.lazyTransitionLocked(time.Now())
	}
	if b.state != StateOpen {
		return 0
	}
	cooldown := b.cooldownLocked()
	rem := cooldown - time.Since(b.lastOpenedAt)
	if rem < 0 {
		return 0
	}
	return rem
}

// Peek 预判是否放行，但不占用 HalfOpen 探测名额（选渠候选过滤用）。
// 选中渠道后仍必须以 Allow 正式占位；两次判定之间状态可能变化。
func (b *Breaker) Peek() AllowResult {
	if b.atomicState.Load() == stateClosedCode {
		return AllowResult{Allowed: true, State: StateClosed}
	}
	return b.admit(peekAdmission)
}

// RecordSuccess 记录一次成功请求。HalfOpen 下释放探测名额并累计连续成功。
func (b *Breaker) RecordSuccess() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.recordSuccessLocked()
}

// RecordSuccessGeneration 带状态代次的成功记账：代次不匹配时忽略
// （迟到结果不得释放新许可的探测名额）。
func (b *Breaker) RecordSuccessGeneration(generation uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.generationMatchesLocked(generation) {
		return
	}
	b.recordSuccessLocked()
}

// RecordFailure 记录一次失败请求。Closed 下累计连续失败与错误率；HalfOpen 下立即回 Open。
func (b *Breaker) RecordFailure() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.recordFailureLocked(time.Now())
}

// RecordFailureGeneration 带状态代次的失败记账：代次不匹配时忽略。
func (b *Breaker) RecordFailureGeneration(generation uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.generationMatchesLocked(generation) {
		return
	}
	b.recordFailureLocked(time.Now())
}

// RecordNeutral 记录一次"不应影响健康度"的请求结果（客户端取消、内容审核拦截等）。
// 只释放 HalfOpen 探测名额，不改变任何计数与状态。
func (b *Breaker) RecordNeutral() {
	if b.atomicState.Load() == stateClosedCode {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	b.recordNeutralLocked()
}

// RecordNeutralGeneration 带状态代次的中性记账：代次不匹配时忽略。
func (b *Breaker) RecordNeutralGeneration(generation uint64) {
	if b.atomicState.Load() == stateClosedCode {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if !b.generationMatchesLocked(generation) {
		return
	}
	b.recordNeutralLocked()
}

// generationMatchesLocked 判断记账代次与当前代次一致。
// 代次一致的迟到记账才作用于当前状态；Reset 后的旧请求结果被忽略。
func (b *Breaker) generationMatchesLocked(generation uint64) bool {
	return generation == b.generation
}

// Reset 手动重置到 Closed 并清零全部计数。
func (b *Breaker) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.resetLocked()
}

// Snapshot 返回当前状态快照（用于 API 展示）。
type Snapshot struct {
	State                State  `json:"state"`
	ConsecutiveFailures  int    `json:"consecutiveFailures"`
	TotalRequests        int    `json:"totalRequests"`
	FailedRequests       int    `json:"failedRequests"`
	LastOpenedAt         string `json:"lastOpenedAt,omitempty"`
	HalfOpenInFlight     int    `json:"halfOpenInFlight"`
	CooldownRemainingSec int    `json:"cooldownRemainingSeconds,omitempty"`
	ChannelName          string `json:"channelName,omitempty"` // 仅 SnapshotEntry 填充
}

func (b *Breaker) Snapshot() Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()

	snap := Snapshot{
		State:               b.state,
		ConsecutiveFailures: b.consecutiveFailures,
		TotalRequests:       b.totalRequests,
		FailedRequests:      b.failedRequests,
		HalfOpenInFlight:    b.halfOpenInFlight,
	}
	if !b.lastOpenedAt.IsZero() {
		snap.LastOpenedAt = b.lastOpenedAt.Format(time.RFC3339)
	}
	if b.state == StateOpen {
		cooldown := b.cooldownLocked()
		remaining := cooldown - time.Since(b.lastOpenedAt)
		if remaining < 0 {
			remaining = 0
		}
		snap.CooldownRemainingSec = int(remaining.Seconds())
	}
	return snap
}

func (b *Breaker) cooldownLocked() time.Duration {
	if b.currentCooldown > 0 {
		return b.currentCooldown
	}
	return b.config.Cooldown
}

// lazyTransitionLocked 在被查询时惰性推进 Open → HalfOpen。
// 已经是 HalfOpen 时不重置在途计数，
// 避免并发查询把探测名额误清空。
func (b *Breaker) lazyTransitionLocked(now time.Time) {
	if b.state != StateOpen {
		return
	}
	cooldown := b.cooldownLocked()
	if now.Sub(b.lastOpenedAt) < cooldown {
		return
	}
	b.state = StateHalfOpen
	b.consecutiveSuccesses = 0
	b.halfOpenInFlight = 0
	b.generation++ // 新一轮探测开始：上一轮迟到结果不再作用于本轮
	b.atomicState.Store(stateHalfOpenCode)
	b.atomicGen.Store(b.generation)
	log.Printf("[Circuit-Probe] 熔断冷却到期，进入半开状态（探测限额: 1）")
}

func (b *Breaker) recordSuccessLocked() {
	releaseProbe := (b.state == StateHalfOpen || b.state == StateOpen) && b.halfOpenInFlight > 0
	if releaseProbe {
		b.halfOpenInFlight--
	}

	switch b.state {
	case StateHalfOpen:
		b.consecutiveFailures = 0
		b.lastFailureAt = time.Time{}
		b.consecutiveSuccesses++
		if b.consecutiveSuccesses >= b.config.SuccessThreshold {
			b.resetLocked()
			log.Printf("[Circuit-Close] 半开探测连续成功 %d 次，熔断恢复", b.config.SuccessThreshold)
		}
	case StateOpen:
		// 若是兜底探测在冷却期内成功，推进到 HalfOpen（或直接恢复 Closed）。
		if releaseProbe {
			b.state = StateHalfOpen
			b.atomicState.Store(stateHalfOpenCode)
			b.consecutiveFailures = 0
			b.lastFailureAt = time.Time{}
			b.consecutiveSuccesses = 1
			if b.consecutiveSuccesses >= b.config.SuccessThreshold {
				b.resetLocked()
				log.Printf("[Circuit-Close] 兜底探测成功，熔断恢复")
			} else {
				log.Printf("[Circuit-Probe] 兜底探测成功，进入半开状态")
			}
		}
	default:
		b.consecutiveFailures = 0
		b.lastFailureAt = time.Time{}
		b.totalRequests++
	}
}

func (b *Breaker) recordFailureLocked(now time.Time) {
	releaseProbe := (b.state == StateHalfOpen || b.state == StateOpen) && b.halfOpenInFlight > 0
	if releaseProbe {
		b.halfOpenInFlight--
	}

	switch b.state {
	case StateHalfOpen:
		// 探测失败立即回 Open 重新计时，并应用渐进式退避。
		b.tripOpenLocked(now)
		log.Printf("[Circuit-Open] 半开探测失败，重新熔断并重置冷却计时（冷却: %v）", b.currentCooldown)
	case StateOpen:
		// 冷却期内的失败回报（含兜底探测失败）：忽略，不重复延长冷却。
	default:
		// 失败合并窗口：短时间内的突发连续失败合并为 1 次，防止单次网络抖动瞬时打满阈值。
		if b.config.FailureMergeWindow > 0 && !b.lastFailureAt.IsZero() && now.Sub(b.lastFailureAt) < b.config.FailureMergeWindow {
			return
		}
		b.lastFailureAt = now
		b.totalRequests++
		b.failedRequests++
		b.consecutiveFailures++
		b.consecutiveSuccesses = 0

		if b.consecutiveFailures >= b.config.FailureThreshold {
			b.tripOpenLocked(now)
			log.Printf("[Circuit-Open] 连续失败 %d 次触发熔断（冷却: %v）", b.consecutiveFailures, b.currentCooldown)
			return
		}
		if b.totalRequests >= b.config.MinRequests {
			errorRate := float64(b.failedRequests) / float64(b.totalRequests)
			if errorRate >= b.config.ErrorRateThreshold {
				b.tripOpenLocked(now)
				log.Printf("[Circuit-Open] 错误率 %.0f%%（%d/%d）触发熔断（冷却: %v）", errorRate*100, b.failedRequests, b.totalRequests, b.currentCooldown)
			}
		}
	}
}

func (b *Breaker) recordNeutralLocked() {
	if (b.state == StateHalfOpen || b.state == StateOpen) && b.halfOpenInFlight > 0 {
		b.halfOpenInFlight--
	}
}

func (b *Breaker) tripOpenLocked(now time.Time) {
	if b.state == StateHalfOpen {
		next := b.currentCooldown * 2
		if next <= 0 {
			next = b.config.Cooldown * 2
		}
		if b.config.MaxCooldown > 0 && next > b.config.MaxCooldown {
			next = b.config.MaxCooldown
		}
		b.currentCooldown = next
	} else {
		b.currentCooldown = b.config.Cooldown
	}
	b.state = StateOpen
	b.lastOpenedAt = now
	b.halfOpenInFlight = 0
	b.consecutiveSuccesses = 0
	b.generation++ // 重新熔断：在途探测的迟到结果不再作用于新一轮状态
	// 离开 Closed 时先写非 Closed 状态再更新 generation，保证 Allow 原子快路径线性化。
	b.atomicState.Store(stateOpenCode)
	b.atomicGen.Store(b.generation)
}

func (b *Breaker) resetLocked() {
	b.state = StateClosed
	b.consecutiveFailures = 0
	b.consecutiveSuccesses = 0
	b.totalRequests = 0
	b.failedRequests = 0
	b.lastOpenedAt = time.Time{}
	b.lastFailureAt = time.Time{}
	b.currentCooldown = b.config.Cooldown
	b.halfOpenInFlight = 0
	b.generation++ // 手动重置：旧请求的迟到结果不得归还新探测的名额
	// 回到 Closed 时先更新 generation 再公开 Closed，防止无锁 Allow 返回旧代次。
	b.atomicGen.Store(b.generation)
	b.atomicState.Store(stateClosedCode)
}
