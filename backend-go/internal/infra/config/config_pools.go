package config

import (
	"crypto/rand"
	"fmt"
	"slices"
	"sort"
	"strings"
)

const (
	DefaultChannelPoolID    = "default"
	FallbackChannelPoolName = "兜底分组"
)

// ChannelPool 是同一 API 类型内独立执行故障转移的渠道分组。
// ModelMatcher 为单个大小写无关的 contains 规则；default 分组固定作为兜底分组。
type ChannelPool struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ModelMatcher string `json:"modelMatcher"`
	Priority     int    `json:"priority"`
}

type ChannelPoolUpdate struct {
	Name         *string `json:"name"`
	ModelMatcher *string `json:"modelMatcher"`
}

type ChannelPoolLayout struct {
	PoolID     string   `json:"poolId"`
	ChannelIDs []string `json:"channelIds"`
}

func defaultChannelPool() ChannelPool {
	return ChannelPool{ID: DefaultChannelPoolID, Name: FallbackChannelPoolName, ModelMatcher: "*", Priority: 1}
}

func normalizePoolMatcher(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func normalizeChannelPools(pools []ChannelPool) ([]ChannelPool, error) {
	result := make([]ChannelPool, 0, len(pools)+1)
	seenIDs := make(map[string]struct{}, len(pools)+1)
	seenNames := make(map[string]struct{}, len(pools)+1)
	seenMatchers := make(map[string]struct{}, len(pools)+1)
	hasDefault := false

	for _, pool := range pools {
		pool.ID = strings.TrimSpace(pool.ID)
		pool.Name = strings.TrimSpace(pool.Name)
		pool.ModelMatcher = normalizePoolMatcher(pool.ModelMatcher)
		if IsFreeModel(pool.ModelMatcher) && pool.ID != FreeChannelPoolID {
			return nil, proxyConfigErrorf("free 和 free/ 为内置免费分组专用规则，不能用于普通分组")
		}
		if pool.ID == DefaultChannelPoolID {
			// default 是兼容旧配置的稳定 ID，其名称和规则固定为兜底语义。
			pool.Name = FallbackChannelPoolName
			pool.ModelMatcher = "*"
		} else if pool.ModelMatcher == "*" {
			return nil, proxyConfigErrorf("捕获规则 * 只能由兜底分组使用")
		}
		if strings.ContainsRune(pool.ID, '\x00') {
			return nil, proxyConfigErrorf("分组 ID 不能包含空字符")
		}
		if pool.ID == "" || pool.Name == "" || pool.ModelMatcher == "" {
			return nil, proxyConfigErrorf("分组的名称和捕获规则不能为空")
		}
		if _, exists := seenIDs[pool.ID]; exists {
			return nil, proxyConfigErrorf("分组 ID 重复: %s", pool.ID)
		}
		nameKey := strings.ToLower(pool.Name)
		if _, exists := seenNames[nameKey]; exists {
			return nil, proxyConfigErrorf("分组名称重复: %s", pool.Name)
		}
		if _, exists := seenMatchers[pool.ModelMatcher]; exists {
			return nil, proxyConfigErrorf("分组捕获规则重复: %s", pool.ModelMatcher)
		}
		if pool.ID == DefaultChannelPoolID {
			hasDefault = true
		}
		seenIDs[pool.ID] = struct{}{}
		seenNames[nameKey] = struct{}{}
		seenMatchers[pool.ModelMatcher] = struct{}{}
		result = append(result, pool)
	}

	if !hasDefault {
		if _, exists := seenNames[FallbackChannelPoolName]; exists {
			return nil, proxyConfigErrorf("分组名称重复: %s", FallbackChannelPoolName)
		}
		result = append(result, defaultChannelPool())
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].ID == DefaultChannelPoolID {
			return false
		}
		if result[j].ID == DefaultChannelPoolID {
			return true
		}
		if result[i].Priority != result[j].Priority {
			return result[i].Priority < result[j].Priority
		}
		return result[i].ID < result[j].ID
	})
	for index := range result {
		result[index].Priority = index + 1
	}
	return result, nil
}

// SelectChannelPoolRoute 返回本次请求的有序分组路由：最长规则命中的分组在前，
// 兜底分组在后；没有具体规则命中时仅返回兜底分组。
func SelectChannelPoolRoute(pools []ChannelPool, model string) ([]ChannelPool, error) {
	if IsFreeModel(model) {
		for _, pool := range pools {
			if pool.ID == FreeChannelPoolID {
				return []ChannelPool{pool}, nil
			}
		}
		return nil, proxyConfigErrorf("未配置免费分组")
	}
	model = strings.ToLower(strings.TrimSpace(model))
	var selected *ChannelPool
	var fallback *ChannelPool
	for index := range pools {
		pool := &pools[index]
		if pool.ID == FreeChannelPoolID {
			continue
		}
		if pool.ID == DefaultChannelPoolID {
			fallback = pool
			continue
		}
		if !strings.Contains(model, pool.ModelMatcher) {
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

func newChannelPoolID() string {
	return "pool_" + rand.Text()
}

func (cm *ConfigManager) GetChannelPools(kind string) []ChannelPool {
	snapshot := cm.readSnapshot()
	cs, err := snapshot.config.channelSetFor(kind)
	if err != nil {
		return nil
	}
	return slices.Clone(*cs.pools)
}

// CatalogPoolSnapshot 在同一个配置版本中读取公开模型目录所需的分组和免费开关。
func (cm *ConfigManager) CatalogPoolSnapshot() (map[string][]ChannelPool, bool) {
	snapshot := cm.readSnapshot()

	sets := snapshot.config.channelSets()
	pools := make(map[string][]ChannelPool, len(sets))
	for _, set := range sets {
		pools[set.kind] = slices.Clone(*set.pools)
	}
	free := snapshot.config.FreeChannels
	return pools, free != nil && free.Kilo.Enabled
}

func (cm *ConfigManager) CreateChannelPool(kind string, pool ChannelPool) (ChannelPool, error) {
	var created ChannelPool
	err := cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		pool.ID = newChannelPoolID()
		pool.Priority = len(*cs.pools) + 1
		if err := normalizePoolEdit(cs, append(*cs.pools, pool)); err != nil {
			return err
		}
		for _, item := range *cs.pools {
			if item.ID == pool.ID {
				created = item
				return nil
			}
		}
		return fmt.Errorf("创建分组失败")
	})
	if err != nil {
		return ChannelPool{}, err
	}
	return created, nil
}

func (cm *ConfigManager) UpdateChannelPool(kind string, id string, update ChannelPoolUpdate) error {
	if id == FreeChannelPoolID {
		return proxyConfigErrorf("免费分组为内置共享分组，不能修改")
	}
	if id == DefaultChannelPoolID {
		return proxyConfigErrorf("兜底分组的名称和捕获规则不能修改")
	}
	return cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		pools := *cs.pools
		for index := range pools {
			if pools[index].ID != id {
				continue
			}
			if update.Name != nil {
				pools[index].Name = *update.Name
			}
			if update.ModelMatcher != nil {
				pools[index].ModelMatcher = *update.ModelMatcher
			}
			return normalizePoolEdit(cs, pools)
		}
		return proxyConfigErrorf("分组不存在")
	})
}

func normalizePoolEdit(cs *channelSet, pools []ChannelPool) error {
	normalized, err := normalizeChannelPools(pools)
	if err == nil {
		*cs.pools = normalized
	}
	return err
}

// SaveChannelPoolLayout 原子更新渠道归属与各分组内部的故障转移顺序。
func (cm *ConfigManager) SaveChannelPoolLayout(kind string, layout []ChannelPoolLayout) error {
	return cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		pools := *cs.pools
		upstreams := *cs.upstreams

		if len(layout) != len(pools) {
			return proxyConfigErrorf("分组布局不完整: 收到 %d 个分组，实际需要 %d 个", len(layout), len(pools))
		}
		seenPools := make(map[string]bool, len(pools))
		for _, pool := range pools {
			seenPools[pool.ID] = false
		}
		indexes := make(map[string]int, len(upstreams))
		for i := range upstreams {
			if upstreams[i].Status != ChannelStatusDeleted {
				indexes[upstreams[i].ID] = i
			}
		}
		order := make([]int, 0, len(upstreams))
		seen := make([]bool, len(upstreams))
		for _, item := range layout {
			poolID := strings.TrimSpace(item.PoolID)
			if used, ok := seenPools[poolID]; !ok {
				return proxyConfigErrorf("指定的分组不存在: %s", poolID)
			} else if used {
				return proxyConfigErrorf("分组布局重复: %s", poolID)
			}
			seenPools[poolID] = true
			for _, rawID := range item.ChannelIDs {
				id := strings.TrimSpace(rawID)
				index, ok := indexes[id]
				if !ok {
					return proxyConfigErrorf("渠道不存在: %s", id)
				}
				if seen[index] {
					return proxyConfigErrorf("渠道在布局中重复: %s", id)
				}
				upstream := &upstreams[index]
				if upstream.ExcludeFromConversation {
					return proxyConfigErrorf("公用图片理解渠道不能加入模型路由分组: %s", upstream.Name)
				}
				if (poolID == FreeChannelPoolID) != (upstream.BuiltinProvider != "") {
					return proxyConfigErrorf("免费渠道不能移出免费分组，普通渠道也不能移入")
				}
				upstream.PoolID = poolID
				seen[index] = true
				order = append(order, index)
			}
		}
		for i := range upstreams {
			if !seen[i] && !upstreams[i].ExcludeFromConversation && IsChannelSchedulable(&upstreams[i]) {
				return proxyConfigErrorf("分组布局缺少渠道: %s", upstreams[i].Name)
			}
		}
		applyChannelOrder(upstreams, order, seen)
		return nil
	})
}

func (cm *ConfigManager) DeleteChannelPool(kind string, id string) error {
	_, err := cm.DeleteChannelPoolWithChannels(kind, id)
	return err
}

// RemovedPoolChannel 保留删除前的索引，供调度器清理指标。
type RemovedPoolChannel struct {
	Upstream UpstreamConfig
	Index    int
}

// DeleteChannelPoolWithChannels 在同一次配置提交中删除分组及其全部渠道。
func (cm *ConfigManager) DeleteChannelPoolWithChannels(kind string, id string) ([]RemovedPoolChannel, error) {
	if id == FreeChannelPoolID {
		return nil, proxyConfigErrorf("免费分组为内置共享分组，不能删除")
	}
	if id == DefaultChannelPoolID {
		return nil, proxyConfigErrorf("兜底分组不能删除")
	}
	removed := make([]RemovedPoolChannel, 0)
	err := cm.mutateChannelSet(kind, func(candidate *Config, cs *channelSet) error {
		pools := *cs.pools
		filtered := slices.DeleteFunc(pools, func(pool ChannelPool) bool { return pool.ID == id })
		if len(filtered) == len(pools) {
			return proxyConfigErrorf("分组不存在")
		}
		if err := normalizePoolEdit(cs, filtered); err != nil {
			return err
		}
		upstreams := *cs.upstreams
		targetIDs := make(map[string]struct{})
		for index := range upstreams {
			upstream := &upstreams[index]
			if upstream.PoolID != id || upstream.Status == ChannelStatusDeleted {
				continue
			}
			if err := rejectBuiltinChannel(upstreams, index); err != nil {
				return err
			}
			removed = append(removed, RemovedPoolChannel{Upstream: *upstream, Index: index})
			targetIDs[upstream.ID] = struct{}{}
			*upstream = deletedChannel(upstream)
		}
		normalizeUpstreamPriorities(upstreams)
		candidate.detachVisionLayers(targetIDs)
		return nil
	}, cm.pruneFailedKeysLocked)
	if err != nil && !IsCommittedError(err) {
		return nil, err
	}
	return removed, err
}

func ensurePoolsAndAssignments(pools []ChannelPool, upstreams []UpstreamConfig) ([]ChannelPool, bool, error) {
	swapID := migrateLegacyFallbackGroup(pools)
	normalized, err := normalizeChannelPools(pools)
	if err != nil {
		return nil, false, err
	}
	changed := swapID != "" || !slices.Equal(normalized, pools)
	validIDs := make(map[string]struct{}, len(normalized))
	for _, pool := range normalized {
		validIDs[pool.ID] = struct{}{}
	}
	for index := range upstreams {
		// 内置引用只持久化 ID 与提供方，分组由 materializeFreeChannels 绑定。
		if upstreams[index].Status == ChannelStatusDeleted || upstreams[index].BuiltinProvider != "" {
			continue
		}
		channel := &upstreams[index]
		if channel.PoolID == "" {
			channel.PoolID = DefaultChannelPoolID
			changed = true
		}
		if swapID != "" {
			switch channel.PoolID {
			case DefaultChannelPoolID:
				channel.PoolID = swapID
			case swapID:
				channel.PoolID = DefaultChannelPoolID
			}
		}
		if channel.PoolID == FreeChannelPoolID {
			return nil, false, proxyConfigErrorf("免费分组仅供内置免费渠道使用")
		}
		if _, exists := validIDs[channel.PoolID]; !exists {
			return nil, false, proxyConfigErrorf("渠道 %q 指定了不存在的分组 %q", channel.Name, channel.PoolID)
		}
	}
	return normalized, changed, nil
}

// 仅在读取候选时交换旧版 default 与通配分组的规则，返回需要同时交换渠道归属的分组 ID。
func migrateLegacyFallbackGroup(pools []ChannelPool) string {
	var original, wildcard *ChannelPool
	for i := range pools {
		pool := &pools[i]
		if strings.TrimSpace(pool.ID) == DefaultChannelPoolID {
			original = pool
		} else if normalizePoolMatcher(pool.ModelMatcher) == "*" {
			wildcard = pool
		}
	}
	if original == nil || wildcard == nil || normalizePoolMatcher(original.ModelMatcher) == "*" {
		return ""
	}
	wildcard.Name, wildcard.ModelMatcher = original.Name, original.ModelMatcher
	original.Name, original.ModelMatcher = FallbackChannelPoolName, "*"
	return strings.TrimSpace(wildcard.ID)
}

func poolExists(pools []ChannelPool, id string) bool {
	for _, pool := range pools {
		if pool.ID == id {
			return true
		}
	}
	return false
}

// ValidateChannelPoolAssignment 确保渠道只能归属当前 API 类型中存在的分组。
func ValidateChannelPoolAssignment(pools []ChannelPool, poolID string) error {
	if poolID == FreeChannelPoolID {
		return proxyConfigErrorf("免费分组仅供内置免费渠道使用")
	}
	if !poolExists(pools, strings.TrimSpace(poolID)) {
		return proxyConfigErrorf("指定的分组不存在")
	}
	return nil
}
