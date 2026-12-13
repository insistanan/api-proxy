package config

import (
	"fmt"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"sort"
	"strings"
	"time"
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
	rawPools        []ChannelPool
	normalizedPools []ChannelPool
	poolsValid      bool
	allSlots        []ChannelSlot
	slotsByPool     map[string][]ChannelSlot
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
		rawPools := *set.pools
		normalized, err := normalizeChannelPools(rawPools)
		view := &channelKindView{
			rawPools:        rawPools,
			normalizedPools: normalized,
			poolsValid:      err == nil,
			slotsByPool:     make(map[string][]ChannelSlot, len(rawPools)+1),
		}
		upstreams := *set.upstreams
		for i := range upstreams {
			upstream := &upstreams[i]
			if !IsChannelSchedulable(upstream) || upstream.ExcludeFromConversation {
				continue
			}
			status := upstream.Status
			if status == "" {
				status = "active"
			}
			poolID := strings.TrimSpace(upstream.PoolID)
			if poolID == "" {
				poolID = DefaultChannelPoolID
			}
			priority := upstream.Priority
			if priority == 0 {
				priority = i + 1
			}
			slot := ChannelSlot{
				Index:    i,
				Name:     upstream.Name,
				Priority: priority,
				Status:   status,
				Upstream: upstream,
			}
			view.allSlots = append(view.allSlots, slot)
			view.slotsByPool[poolID] = append(view.slotsByPool[poolID], slot)
		}
		sortChannelSlots := func(slots []ChannelSlot) {
			sort.Slice(slots, func(i, j int) bool {
				if slots[i].Priority != slots[j].Priority {
					return slots[i].Priority < slots[j].Priority
				}
				return slots[i].Index < slots[j].Index
			})
		}
		sortChannelSlots(view.allSlots)
		for poolID, slots := range view.slotsByPool {
			sortChannelSlots(slots)
			view.slotsByPool[poolID] = slots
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

func (cm *ConfigManager) readSnapshot() *configSnapshot {
	if published := cm.published.Load(); published != nil {
		return published
	}
	// 零值管理器用于未启动的装配和同包夹具；正式实例在构造完成前已发布。
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	snap := &configSnapshot{
		config:                cloneConfig(cm.config),
		admission:             cm.admission,
		keepaliveEnabled:      cm.keepaliveEnabled,
		keepaliveRevision:     cm.keepaliveRevision,
		contentSafetyRevision: cm.contentSafetyRevision,
		keepaliveSince:        cm.keepaliveSince,
	}
	snap.channelViews = buildChannelViews(&snap.config)
	return snap
}

// GetSchedulableChannels 返回已发布快照中预分组、按配置优先级排好序的可调度渠道只读切片。
// poolID 为空返回该协议全部可调度渠道。调用方不得修改返回的切片或其 Upstream 指针内容。
func (cm *ConfigManager) GetSchedulableChannels(kind, poolID string) ([]ChannelSlot, error) {
	snapshot := cm.readSnapshot()
	view, ok := snapshot.channelViews[kind]
	if !ok {
		if _, err := snapshot.config.channelSetFor(kind); err != nil {
			return nil, err
		}
		return nil, nil
	}
	if poolID == "" {
		return view.allSlots, nil
	}
	return view.slotsByPool[poolID], nil
}

// SelectPoolRoute 基于已发布快照的预规范化分组视图计算有序分组路由，
// 避免热路径重复拷贝分组列表及反复执行 normalizeChannelPools。
func (cm *ConfigManager) SelectPoolRoute(kind, model, poolID string) ([]ChannelPool, error) {
	snapshot := cm.readSnapshot()
	view, ok := snapshot.channelViews[kind]
	if !ok {
		if _, err := snapshot.config.channelSetFor(kind); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("未配置 %s 分组", kind)
	}
	return selectPoolRouteFromView(view, model, poolID)
}

// GetChannelCopyByIndex 返回指定协议下标对应的单个渠道深拷贝，不克隆其余渠道。
func (cm *ConfigManager) GetChannelCopyByIndex(kind string, index int) (*UpstreamConfig, error) {
	snapshot := cm.readSnapshot()
	cs, err := snapshot.config.channelSetFor(kind)
	if err != nil {
		return nil, err
	}
	upstreams := *cs.upstreams
	if index < 0 || index >= len(upstreams) {
		return nil, nil
	}
	return upstreams[index].Clone(), nil
}

// SelectSchedulablePools 在同一配置快照版本中完成分组路由并返回各分组的预排序只读渠道切片。
func (cm *ConfigManager) SelectSchedulablePools(kind, model, poolID string) ([]ChannelPool, [][]ChannelSlot, error) {
	snapshot := cm.readSnapshot()
	view, ok := snapshot.channelViews[kind]
	if !ok {
		if _, err := snapshot.config.channelSetFor(kind); err != nil {
			return nil, nil, err
		}
		return nil, nil, fmt.Errorf("未配置 %s 分组", kind)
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
	if poolID != "" {
		if IsFreeModel(model) != (poolID == FreeChannelPoolID) {
			return nil, fmt.Errorf("免费模型只能使用免费分组，免费分组仅接受 free 或 free/模型ID")
		}
		for _, pool := range view.rawPools {
			if pool.ID == poolID {
				return []ChannelPool{pool}, nil
			}
		}
		return nil, fmt.Errorf("指定分组 %q 不存在", poolID)
	}
	if IsFreeModel(model) {
		for _, pool := range view.rawPools {
			if pool.ID == FreeChannelPoolID {
				return []ChannelPool{pool}, nil
			}
		}
		return nil, proxyConfigErrorf("未配置免费分组")
	}
	if !view.poolsValid {
		return SelectChannelPoolRoute(view.rawPools, model)
	}
	normalizedModel := strings.ToLower(strings.TrimSpace(model))
	var selected *ChannelPool
	var fallback *ChannelPool
	for index := range view.normalizedPools {
		pool := &view.normalizedPools[index]
		if pool.ID == FreeChannelPoolID {
			continue
		}
		if pool.ID == DefaultChannelPoolID {
			fallback = pool
			continue
		}
		if !strings.Contains(normalizedModel, pool.ModelMatcher) {
			continue
		}
		if selected == nil || len(pool.ModelMatcher) > len(selected.ModelMatcher) ||
			(len(pool.ModelMatcher) == len(selected.ModelMatcher) && pool.Priority < selected.Priority) {
			selected = pool
		}
	}
	if fallback == nil {
		return nil, proxyConfigErrorf("配置缺少兜底分组")
	}
	route := make([]ChannelPool, 0, 2)
	if selected != nil {
		route = append(route, *selected)
	}
	route = append(route, *fallback)
	return route, nil
}
