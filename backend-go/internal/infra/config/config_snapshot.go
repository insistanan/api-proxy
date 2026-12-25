package config

import (
	"fmt"
	"log"
	"maps"
	"sort"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
)

// ChannelSlot 是已发布只读快照中按配置顺序排好序的可调度渠道视图条目。
// Upstream 指向不可变快照元素，调用方仅做只读筛选；确定选中后再 Clone() 返回可写副本。
type ChannelSlot struct {
	Index    int
	Name     string
	Priority int
	Status   string
	Upstream *UpstreamConfig
}

type channelKindView struct {
	name        string
	pools       []ChannelPool
	allSlots    []ChannelSlot
	slotsByPool map[string][]ChannelSlot
}

// configSnapshot 发布后只读；配置、派生渠道视图与保活代次属于同一个版本。
// 写事务继续由 mu 串行化，文件与历史 Key 的收尾不会阻塞已发布快照读取。
type configSnapshot struct {
	config                Config
	admission             *upstreamcontrol.Controller
	keepaliveEnabled      bool
	keepaliveRevision     uint64
	contentSafetyRevision uint64
	keepaliveSince        map[string]time.Time
	channelViews          map[string]*channelKindView
}

func buildChannelViews(cfg *Config) map[string]*channelKindView {
	sets := cfg.channelSets()
	views := make(map[string]*channelKindView, len(sets))
	for _, set := range sets {
		view := &channelKindView{
			name:        set.name,
			pools:       *set.pools,
			slotsByPool: make(map[string][]ChannelSlot, len(*set.pools)),
		}
		upstreams := *set.upstreams
		for i := range upstreams {
			upstream := &upstreams[i]
			if !IsChannelSchedulable(upstream) || upstream.ExcludeFromConversation {
				continue
			}
			slot := ChannelSlot{
				Index:    i,
				Name:     upstream.Name,
				Priority: upstream.Priority,
				Status:   upstream.Status,
				Upstream: upstream,
			}
			view.allSlots = append(view.allSlots, slot)
		}
		// 同优先级按原下标排序，各分组直接沿用全表顺序。
		sort.SliceStable(view.allSlots, func(i, j int) bool {
			return view.allSlots[i].Priority < view.allSlots[j].Priority
		})
		for _, slot := range view.allSlots {
			id := slot.Upstream.PoolID
			view.slotsByPool[id] = append(view.slotsByPool[id], slot)
		}
		views[set.kind] = view
	}
	return views
}

func (cm *ConfigManager) publishReadSnapshotLocked() {
	snap := &configSnapshot{
		config:                cm.config,
		admission:             cm.admission,
		keepaliveEnabled:      cm.keepaliveEnabled,
		keepaliveRevision:     cm.keepaliveRevision,
		contentSafetyRevision: cm.contentSafetyRevision,
		keepaliveSince:        cm.keepaliveSince,
	}
	snap.channelViews = buildChannelViews(&snap.config)
	cm.published.Store(snap)
}

// NewConfigManager 在返回前发布首个快照，读取不需要回到写锁。
func (cm *ConfigManager) readSnapshot() *configSnapshot {
	return cm.published.Load()
}

// GetSchedulableChannels 返回已发布快照中预分组、按配置优先级排好序的可调度渠道只读切片。
// poolID 为空返回该协议全部可调度渠道。调用方不得修改返回的切片或其 Upstream 指针内容。
func (cm *ConfigManager) GetSchedulableChannels(kind, poolID string) ([]ChannelSlot, error) {
	snapshot := cm.readSnapshot()
	view, ok := snapshot.channelViews[kind]
	if !ok {
		return nil, proxyConfigErrorf("不支持的渠道类型: %s", kind)
	}
	if poolID == "" {
		return view.allSlots, nil
	}
	return view.slotsByPool[poolID], nil
}

// CurrentChannelForModel 按分组优先级选择首个活跃渠道，返回同一快照中的只读渠道及原下标。
func (cm *ConfigManager) CurrentChannelForModel(kind, model string) (*UpstreamConfig, int, error) {
	view, ok := cm.readSnapshot().channelViews[kind]
	if !ok {
		return nil, -1, proxyConfigErrorf("不支持的渠道类型: %s", kind)
	}
	route, err := SelectChannelPoolRoute(view.pools, model)
	if err != nil {
		return nil, -1, err
	}
	for _, pool := range route {
		for _, slot := range view.slotsByPool[pool.ID] {
			if slot.Status == ChannelStatusActive {
				return slot.Upstream, slot.Index, nil
			}
		}
	}
	return nil, -1, fmt.Errorf("命中分组及兜底分组均没有可用的%s渠道", view.name)
}

// SelectSchedulablePools 在同一配置快照版本中完成分组路由并返回各分组的预排序只读渠道切片。
func (cm *ConfigManager) SelectSchedulablePools(kind, model, poolID string) ([]ChannelPool, [][]ChannelSlot, error) {
	view, ok := cm.readSnapshot().channelViews[kind]
	if !ok {
		return nil, nil, proxyConfigErrorf("不支持的渠道类型: %s", kind)
	}
	route, err := selectPoolRouteFromView(view, model, poolID)
	if err != nil {
		return nil, nil, err
	}
	slots := make([][]ChannelSlot, len(route))
	for i, pool := range route {
		slots[i] = view.slotsByPool[pool.ID]
	}
	return route, slots, nil
}

func selectPoolRouteFromView(view *channelKindView, model, poolID string) ([]ChannelPool, error) {
	if poolID == "" {
		return SelectChannelPoolRoute(view.pools, model)
	}
	if IsFreeModel(model) != (poolID == FreeChannelPoolID) {
		return nil, fmt.Errorf("免费模型只能使用免费分组，免费分组仅接受 free 或 free/模型ID")
	}
	for _, pool := range view.pools {
		if pool.ID == poolID {
			return []ChannelPool{pool}, nil
		}
	}
	return nil, fmt.Errorf("指定分组 %q 不存在", poolID)
}

// 未按入口配置时保留旧全局开关。
type protocolFlag bool

const (
	fuzzyModeFlag      protocolFlag = false
	circuitBreakerFlag protocolFlag = true
)

func (f protocolFlag) fields(cfg *Config) (*bool, *map[string]bool) {
	if f == circuitBreakerFlag {
		return &cfg.CircuitBreakerEnabled, &cfg.CircuitBreakerByProtocol
	}
	return &cfg.FuzzyModeEnabled, &cfg.FuzzyModeByProtocol
}

func protocolFlagEnabled(global bool, overrides map[string]bool, protocol string) bool {
	if enabled, ok := overrides[protocol]; ok {
		return enabled
	}
	return global
}

func (cm *ConfigManager) GetFuzzyModeEnabledForProtocol(protocol string) bool {
	cfg := &cm.readSnapshot().config
	return protocolFlagEnabled(cfg.FuzzyModeEnabled, cfg.FuzzyModeByProtocol, protocol)
}

func (cm *ConfigManager) GetCircuitBreakerEnabledForProtocol(protocol string) bool {
	cfg := &cm.readSnapshot().config
	return protocolFlagEnabled(cfg.CircuitBreakerEnabled, cfg.CircuitBreakerByProtocol, protocol)
}

func (cm *ConfigManager) FuzzyModeSnapshot() (bool, map[string]bool) {
	return cm.protocolFlagSnapshot(fuzzyModeFlag)
}

func (cm *ConfigManager) CircuitBreakerSnapshot() (bool, map[string]bool) {
	return cm.protocolFlagSnapshot(circuitBreakerFlag)
}

func (cm *ConfigManager) protocolFlagSnapshot(flag protocolFlag) (bool, map[string]bool) {
	cfg := &cm.readSnapshot().config
	global, overrides := flag.fields(cfg)
	sets := cfg.channelSets()
	modes := make(map[string]bool, len(sets))
	for _, set := range sets {
		modes[set.kind] = protocolFlagEnabled(*global, *overrides, set.kind)
	}
	return *global, modes
}

func validateProtocolFlags(candidate *Config) error {
	for protocol, identity := range candidate.ClientDisguiseByProtocol {
		if err := validateClientDisguise(protocol, identity); err != nil {
			return err
		}
	}
	for _, spec := range [...]struct {
		overrides map[string]bool
		message   string
	}{
		{candidate.FuzzyModeByProtocol, "故障转移配置无效"},
		{candidate.CircuitBreakerByProtocol, "熔断开关配置无效"},
	} {
		for protocol := range spec.overrides {
			if _, err := candidate.channelSetFor(protocol); err != nil {
				return fmt.Errorf("%s: %w", spec.message, err)
			}
		}
	}
	return nil
}

func (cm *ConfigManager) SetFuzzyModeForProtocol(protocol string, enabled bool) error {
	return cm.setProtocolFlag(fuzzyModeFlag, &protocol, enabled)
}

func (cm *ConfigManager) SetFuzzyModeEnabled(enabled bool) error {
	return cm.setProtocolFlag(fuzzyModeFlag, nil, enabled)
}

func (cm *ConfigManager) SetCircuitBreakerForProtocol(protocol string, enabled bool) error {
	return cm.setProtocolFlag(circuitBreakerFlag, &protocol, enabled)
}

func (cm *ConfigManager) SetCircuitBreakerEnabled(enabled bool) error {
	return cm.setProtocolFlag(circuitBreakerFlag, nil, enabled)
}

func (cm *ConfigManager) setProtocolFlag(flag protocolFlag, protocol *string, enabled bool) error {
	if err := cm.mutateConfig(func(candidate *Config) error {
		global, overrides := flag.fields(candidate)
		if protocol == nil {
			*global, *overrides = enabled, nil
			return nil
		}
		if _, err := candidate.channelSetFor(*protocol); err != nil {
			return err
		}
		if *overrides == nil {
			*overrides = make(map[string]bool)
		}
		(*overrides)[*protocol] = enabled
		return nil
	}); err != nil {
		return err
	}

	status := "关闭"
	if enabled {
		status = "启用"
	}
	switch {
	case flag == fuzzyModeFlag && protocol == nil:
		log.Printf("[Config-FuzzyMode] Fuzzy 模式已%s", status)
	case flag == circuitBreakerFlag && protocol == nil:
		log.Printf("[Config-Circuit] 熔断机制已%s", status)
	case flag == circuitBreakerFlag:
		if !enabled {
			status = "禁用"
		}
		log.Printf("[Config-Circuit] %s 渠道熔断机制已%s", *protocol, status)
	}
	return nil
}

// ClientDisguiseByProtocolSnapshot 返回各入口协议当前生效的全局伪装身份副本。
func (cm *ConfigManager) ClientDisguiseByProtocolSnapshot() map[string]string {
	return maps.Clone(cm.readSnapshot().config.ClientDisguiseByProtocol)
}

func validateClientDisguise(protocol, identity string) error {
	if !IsConversationChannelKind(protocol) {
		return proxyConfigErrorf("protocol 仅支持 messages、responses、chat 或 gemini")
	}
	if !IsClientDisguiseIdentity(identity) {
		return proxyConfigErrorf("identity 仅支持 off、claude-code、codex、antigravity 或 opencode")
	}
	if protocol == "gemini" && identity != ClientDisguiseAntigravity {
		return proxyConfigErrorf("Gemini 入口固定伪装为 Antigravity CLI，无需设置")
	}
	return nil
}

// SetClientDisguiseIdentity 设置指定入口协议的全局伪装身份。
func (cm *ConfigManager) SetClientDisguiseIdentity(protocol, identity string) error {
	if err := validateClientDisguise(protocol, identity); err != nil {
		return err
	}
	if err := cm.mutateConfig(func(candidate *Config) error {
		candidate.ClientDisguiseByProtocol[protocol] = identity
		return nil
	}); err != nil {
		return err
	}

	log.Printf("[Config-ClientDisguise] %s 客户端伪装已设置为 %s", protocol, identity)
	return nil
}
