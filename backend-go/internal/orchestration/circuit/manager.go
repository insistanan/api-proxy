package circuit

import (
	"sync"
	"time"
)

// Manager 管理全部 (kind, channelIndex) 组合的熔断器。
type Manager struct {
	mu          sync.RWMutex
	config      Config
	enabled     bool
	enabledFor  func(kind string) bool // 动态按协议读取开关；nil 时回落到 enabled
	breakers    map[channelKey]*Breaker
	names       map[channelKey]string
	lastEnabled map[string]bool // 上次观察到的各协议开关，用于识别关闭瞬间
}

type channelKey struct {
	kind  string
	index int
}

// NewManager 创建熔断器管理器。enabled=false 时所有 Allow 直接放行（一键回滚开关）。
func NewManager(config Config, enabled bool) *Manager {
	return &Manager{
		config:      config.withDefaults(),
		enabled:     enabled,
		breakers:    make(map[channelKey]*Breaker),
		names:       make(map[channelKey]string),
		lastEnabled: make(map[string]bool),
	}
}

// SetEnabledProvider 注入按入口协议读取的开关；nil 表示回落到构造时的 enabled。
// 关闭某个协议后该协议不再创建熔断器，已有状态在快照查询时被过滤。
func (m *Manager) SetEnabledProvider(provider func(kind string) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabledFor = provider
}

// isEnabledFor 读取指定协议的开关，调用前需持有 m.mu。
func (m *Manager) isEnabledFor(kind string) bool {
	if m.enabledFor != nil {
		return m.enabledFor(kind)
	}
	return m.enabled
}

// enabledForKindLocked 读取开关并处理关闭瞬间：清空该协议的熔断状态，
// 使重新启用时从干净状态开始（不必等旧冷却自然过期）。
func (m *Manager) enabledForKindLocked(kind string) bool {
	enabled := m.isEnabledFor(kind)
	if previous, seen := m.lastEnabled[kind]; seen && previous == enabled {
		return enabled
	}
	m.lastEnabled[kind] = enabled
	if !enabled {
		for key, breaker := range m.breakers {
			if key.kind == kind {
				breaker.Reset()
			}
		}
	}
	return enabled
}

func (m *Manager) getOrCreateLocked(kind string, channelIndex int) *Breaker {
	key := channelKey{kind, channelIndex}
	breaker, exists := m.breakers[key]
	if !exists {
		breaker = NewBreaker(m.config)
		m.breakers[key] = breaker
	}
	return breaker
}

// breakerFor 在单次临界区内读取开关并取得（必要时创建）熔断器。
// 稳态下（开关未变且熔断器已存在）走 RLock 读锁快路径，避免写锁竞争；
// 返回 nil 表示该协议已关闭熔断，调用方必须直接放行/跳过记账。
func (m *Manager) breakerFor(kind string, channelIndex int) *Breaker {
	key := channelKey{kind, channelIndex}
	m.mu.RLock()
	enabled := m.isEnabledFor(kind)
	if previous, seen := m.lastEnabled[kind]; seen && previous == enabled {
		if !enabled {
			m.mu.RUnlock()
			return nil
		}
		if breaker, exists := m.breakers[key]; exists {
			m.mu.RUnlock()
			return breaker
		}
	}
	m.mu.RUnlock()

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.enabledForKindLocked(kind) {
		return nil
	}
	return m.getOrCreateLocked(kind, channelIndex)
}

// Allow 判定某渠道是否放行。enabled=false 或未知渠道（首次出现）时放行。
func (m *Manager) Allow(kind string, channelIndex int) AllowResult {
	breaker := m.breakerFor(kind, channelIndex)
	if breaker == nil {
		return AllowResult{Allowed: true, State: StateClosed}
	}
	return breaker.Allow()
}

// AllowFallbackProbe 在所有渠道均处于 Open 状态时用于兜底探测。
func (m *Manager) AllowFallbackProbe(kind string, channelIndex int) AllowResult {
	breaker := m.breakerFor(kind, channelIndex)
	if breaker == nil {
		return AllowResult{Allowed: true, State: StateClosed}
	}
	return breaker.AllowFallbackProbe()
}

// RemainingCooldown 返回指定渠道的剩余冷却时间。
func (m *Manager) RemainingCooldown(kind string, channelIndex int) time.Duration {
	breaker := m.breakerFor(kind, channelIndex)
	if breaker == nil {
		return 0
	}
	return breaker.RemainingCooldown()
}

// Peek 预判某渠道是否放行，但不占用 HalfOpen 探测名额（选渠候选过滤用）。
// 选中渠道后仍必须以 Allow 正式占位。
func (m *Manager) Peek(kind string, channelIndex int) AllowResult {
	breaker := m.breakerFor(kind, channelIndex)
	if breaker == nil {
		return AllowResult{Allowed: true, State: StateClosed}
	}
	return breaker.Peek()
}

// RecordSuccess 记录渠道成功。
func (m *Manager) RecordSuccess(kind string, channelIndex int) {
	if breaker := m.breakerFor(kind, channelIndex); breaker != nil {
		breaker.RecordSuccess()
	}
}

// RecordSuccessGeneration 带状态代次的成功记账。
func (m *Manager) RecordSuccessGeneration(kind string, channelIndex int, generation uint64) {
	if breaker := m.breakerFor(kind, channelIndex); breaker != nil {
		breaker.RecordSuccessGeneration(generation)
	}
}

// RecordFailure 记录渠道失败。
func (m *Manager) RecordFailure(kind string, channelIndex int) {
	if breaker := m.breakerFor(kind, channelIndex); breaker != nil {
		breaker.RecordFailure()
	}
}

// RecordFailureGeneration 带状态代次的失败记账。
func (m *Manager) RecordFailureGeneration(kind string, channelIndex int, generation uint64) {
	if breaker := m.breakerFor(kind, channelIndex); breaker != nil {
		breaker.RecordFailureGeneration(generation)
	}
}

// RecordNeutral 记录不影响健康度的结果。
func (m *Manager) RecordNeutral(kind string, channelIndex int) {
	if breaker := m.breakerFor(kind, channelIndex); breaker != nil {
		breaker.RecordNeutral()
	}
}

// RecordNeutralGeneration 带状态代次的中性记账。
func (m *Manager) RecordNeutralGeneration(kind string, channelIndex int, generation uint64) {
	if breaker := m.breakerFor(kind, channelIndex); breaker != nil {
		breaker.RecordNeutralGeneration(generation)
	}
}

// Reset 手动重置指定渠道。
func (m *Manager) Reset(kind string, channelIndex int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := channelKey{kind, channelIndex}
	breaker, exists := m.breakers[key]
	if !exists {
		return false
	}
	breaker.Reset()
	return true
}

// SetChannelName 登记渠道名（API 展示用；重复设置以后者为准）。
func (m *Manager) SetChannelName(kind string, channelIndex int, name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.names[channelKey{kind, channelIndex}] = name
}

// Entry Snapshot 的单条导出（附带 kind/channelIndex/channelName）。
type Entry struct {
	Kind         string   `json:"kind"`
	ChannelIndex int      `json:"channelIndex"`
	ChannelName  string   `json:"channelName,omitempty"`
	Snapshot     Snapshot `json:"snapshot"`
}

// Snapshot 导出全部熔断器状态。
func (m *Manager) Snapshot() []Entry {
	return m.snapshot("", false)
}

// SnapshotForKind 只读取指定协议的熔断器状态。
func (m *Manager) SnapshotForKind(kind string) []Entry {
	return m.snapshot(kind, true)
}

func (m *Manager) snapshot(kind string, filter bool) []Entry {
	m.mu.RLock()
	defer m.mu.RUnlock()

	capacity := 0
	if !filter {
		capacity = len(m.breakers)
	}
	entries := make([]Entry, 0, capacity)
	for key, breaker := range m.breakers {
		if filter && key.kind != kind {
			continue
		}
		// 已关闭熔断的协议不再暴露历史熔断态，避免界面显示“已熔断但仍在调度”。
		if !m.isEnabledFor(key.kind) {
			continue
		}
		entries = append(entries, Entry{
			Kind:         key.kind,
			ChannelIndex: key.index,
			ChannelName:  m.names[key],
			Snapshot:     breaker.Snapshot(),
		})
	}
	return entries
}

// SnapshotEntry 返回单个渠道的快照；渠道不存在时返回 Closed 零值快照。
// 用于日志等只需要单渠道状态的场景，避免为读一个状态导出全量。
func (m *Manager) SnapshotEntry(kind string, channelIndex int) Snapshot {
	key := channelKey{kind, channelIndex}
	m.mu.RLock()
	breaker, exists := m.breakers[key]
	name := m.names[key]
	enabled := m.isEnabledFor(kind)
	m.mu.RUnlock()
	if !exists || !enabled {
		return Snapshot{State: StateClosed}
	}
	snap := breaker.Snapshot()
	snap.ChannelName = name
	return snap
}
