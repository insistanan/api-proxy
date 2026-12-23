package config

import (
	"fmt"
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
