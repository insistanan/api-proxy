package config

import (
	"errors"
	"log"
	"strings"
	"time"
)

var ErrChannelIdentityConflict = errors.New("渠道身份已变化，请刷新后重新编辑")
var ErrChannelNotFound = errors.New("渠道不存在或已删除")

// channelSet 把"某一种渠道类型在 Config 里的存放位置"抽象出来，
// 使 CRUD 逻辑不必为每种渠道类型复制一遍。
//
// 写操作只绑定候选配置，保存成功或已过提交点后由 saveConfigLocked 发布。
type channelSet struct {
	kind        string
	name        string            // 日志文案，如 "Messages" / "Chat"
	upstreams   *[]UpstreamConfig // 指向传入配置的对应切片
	pools       *[]ChannelPool    // 指向传入配置的对应池列表
	loadBalance *string           // 指向传入配置的对应负载均衡策略
}

// channelSets 是七组渠道字段的统一映射，供查找、迁移和快照复制复用。
func (cfg *Config) channelSets() []channelSet {
	return []channelSet{
		{"messages", "Messages", &cfg.Upstream, &cfg.MessagePools, &cfg.LoadBalance},
		{"responses", "Responses", &cfg.ResponsesUpstream, &cfg.ResponsesPools, &cfg.ResponsesLoadBalance},
		{"gemini", "Gemini", &cfg.GeminiUpstream, &cfg.GeminiPools, &cfg.GeminiLoadBalance},
		{"chat", "Chat", &cfg.ChatUpstream, &cfg.ChatPools, &cfg.ChatLoadBalance},
		{"images", "Images", &cfg.ImagesUpstream, &cfg.ImagesPools, &cfg.ImagesLoadBalance},
		{"embeddings", "Embeddings", &cfg.EmbeddingsUpstream, &cfg.EmbeddingsPools, &cfg.EmbeddingsLoadBalance},
		{"decisions", "Decisions", &cfg.DecisionsUpstream, &cfg.DecisionsPools, &cfg.DecisionsLoadBalance},
	}
}

// ChannelKinds 从配置字段映射导出渠道类型，装配与管理路由共用同一集合。
func ChannelKinds() []string {
	var cfg Config
	sets := cfg.channelSets()
	kinds := make([]string, 0, len(sets))
	for _, set := range sets {
		kinds = append(kinds, set.kind)
	}
	return kinds
}

// channelSetFor 返回指定渠道类型的存放位置。
// 未知类型显式报错，避免误写入 Messages 配置。
func (cfg *Config) channelSetFor(kind string) (*channelSet, error) {
	for _, set := range cfg.channelSets() {
		if set.kind == kind {
			return &set, nil
		}
	}
	return nil, proxyConfigErrorf("不支持的渠道类型: %s", kind)
}

// ChannelGroup 在同一份配置中取得某协议的渠道和分组。运行态读取方先使用 GetConfig 取得副本。
func (cfg *Config) ChannelGroup(kind string) ([]UpstreamConfig, []ChannelPool, error) {
	set, err := cfg.channelSetFor(kind)
	if err != nil {
		return nil, nil, err
	}
	return *set.upstreams, *set.pools, nil
}

func (cm *ConfigManager) mutateChannelSet(kind string, edit func(*Config, *channelSet) error, afterCommit ...func()) error {
	return cm.mutateConfig(func(candidate *Config) error {
		cs, err := candidate.channelSetFor(kind)
		if err != nil {
			return err
		}
		return edit(candidate, cs)
	}, afterCommit...)
}

// 通用 CRUD 方法（以 messages 版为行为基准，参数化 kind）

// AddChannel 添加指定协议的上游。
// chat/images 版额外做了 DefaultModel TrimSpace，此处统一对所有 kind 做（对 messages 无害）。
func (cm *ConfigManager) AddChannel(kind string, up UpstreamConfig) (AddedUpstream, error) {
	if up.BuiltinProvider != "" {
		return AddedUpstream{}, proxyConfigErrorf("不能通过普通接口创建内置免费渠道")
	}
	if up.Status == ChannelStatusDeleted {
		return AddedUpstream{}, proxyConfigErrorf("不能创建已删除的渠道")
	}
	var result AddedUpstream
	var label, name string
	err := cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		up.DefaultModel = strings.TrimSpace(up.DefaultModel)
		if kind == "images" {
			up.ResponsesModel = strings.TrimSpace(up.ResponsesModel)
		}
		*cs.upstreams, result = addUpstreamOp(*cs.upstreams, *up.Clone())
		added := &(*cs.upstreams)[result.Index]
		label, name = cs.name, added.Name
		return ValidateChannelPoolAssignment(*cs.pools, added.PoolID)
	}, func() { log.Printf("[Config-Upstream] 已添加 %s 上游（优先级1）: %s", label, name) })
	if err != nil && !IsCommittedError(err) {
		return AddedUpstream{}, err
	}
	return result, err
}

// UpdateChannel 部分更新上游（通用版）。
func (cm *ConfigManager) UpdateChannel(kind string, index int, updates UpstreamUpdate) (bool, error) {
	var shouldReset bool
	var label, name string
	err := cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		upstreams := *cs.upstreams
		if err := rejectBuiltinChannel(upstreams, index); err != nil {
			return err
		}
		if updates.ExpectedChannelID != nil && (*updates.ExpectedChannelID == "" || upstreams[index].ID != *updates.ExpectedChannelID) {
			return ErrChannelIdentityConflict
		}
		var err error
		shouldReset, err = applyCommonUpdatesToList(cs, index, updates)
		label, name = cs.name, upstreams[index].Name
		return err
	}, func() { log.Printf("[Config-Upstream] 已更新 %s 上游: [%d] %s", label, index, name) })
	if err != nil && !IsCommittedError(err) {
		return false, err
	}
	return shouldReset, err
}

// RemoveChannel 删除上游（通用版）。
func (cm *ConfigManager) RemoveChannel(kind string, index int, expectedID ...string) (*UpstreamConfig, error) {
	var removed UpstreamConfig
	var label string
	err := cm.mutateChannelSet(kind, func(candidate *Config, cs *channelSet) error {
		upstreams := *cs.upstreams
		if err := rejectBuiltinChannel(upstreams, index, expectedID...); err != nil {
			return err
		}
		upstream := &upstreams[index]
		candidate.detachVisionLayers(map[string]struct{}{upstream.ID: {}})
		removed, label = *upstream, cs.name
		*upstream = deletedChannel(upstream)
		normalizeUpstreamPriorities(upstreams)
		return nil
	}, cm.pruneFailedKeysLocked, func() { log.Printf("[Config-Upstream] 已删除 %s 上游: %s", label, removed.Name) })
	if err != nil && !IsCommittedError(err) {
		return nil, err
	}
	return &removed, err
}

// AddChannelKey 为指定渠道添加 API 密钥。
func (cm *ConfigManager) AddChannelKey(kind string, index int, apiKey string, expectedID ...string) error {
	return cm.changeChannelKey(kind, index, expectedID, func(upstream *UpstreamConfig, label string) error {
		return addAPIKeyOp(upstream, index, apiKey, label)
	})
}

// RemoveChannelKey 从指定渠道移除 API 密钥。
func (cm *ConfigManager) RemoveChannelKey(kind string, index int, apiKey string, expectedID ...string) error {
	return cm.changeChannelKey(kind, index, expectedID, func(upstream *UpstreamConfig, label string) error {
		return removeAPIKeyOp(upstream, index, apiKey, label)
	})
}

// MoveChannelKeyTop 将 API 密钥移到列表顶部。
func (cm *ConfigManager) MoveChannelKeyTop(kind string, index int, apiKey string, expectedID ...string) error {
	return cm.changeChannelKey(kind, index, expectedID, func(upstream *UpstreamConfig, _ string) error {
		return moveAPIKey(upstream.APIKeys, apiKey, true)
	})
}

// MoveChannelKeyBottom 将 API 密钥移到底部。
func (cm *ConfigManager) MoveChannelKeyBottom(kind string, index int, apiKey string, expectedID ...string) error {
	return cm.changeChannelKey(kind, index, expectedID, func(upstream *UpstreamConfig, _ string) error {
		return moveAPIKey(upstream.APIKeys, apiKey, false)
	})
}

func (cm *ConfigManager) changeChannelKey(kind string, index int, expectedID []string, change func(*UpstreamConfig, string) error) error {
	return cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		upstreams := *cs.upstreams
		if err := rejectBuiltinChannel(upstreams, index, expectedID...); err != nil {
			return err
		}
		return change(&upstreams[index], cs.name)
	})
}

// ReorderChannels 按给定顺序重排渠道。
func (cm *ConfigManager) ReorderChannels(kind string, order []int) error {
	return cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		return reorderOp(*cs.upstreams, order, cs.name)
	})
}

// SetChannelStatusFor 设置渠道状态。
func (cm *ConfigManager) SetChannelStatusFor(kind string, index int, status string, expectedID ...string) error {
	return cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		if err := rejectBuiltinChannel(*cs.upstreams, index, expectedID...); err != nil {
			return err
		}
		return setStatusOp(*cs.upstreams, index, status, cs.name)
	})
}

// SetChannelPromotionFor 设置渠道促销期。
func (cm *ConfigManager) SetChannelPromotionFor(kind string, index int, duration time.Duration, count int, expectedID ...string) error {
	return cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		if err := rejectBuiltinChannel(*cs.upstreams, index, expectedID...); err != nil {
			return err
		}
		return setPromotionOp(*cs.upstreams, index, duration, count, cs.name)
	})
}

// SetLoadBalanceFor 设置负载均衡策略。
func (cm *ConfigManager) SetLoadBalanceFor(kind string, strategy string) error {
	err := cm.mutateChannelSet(kind, func(_ *Config, cs *channelSet) error {
		if err := validateLoadBalanceStrategy(strategy); err != nil {
			return err
		}
		*cs.loadBalance = strategy
		return nil
	})
	if err != nil {
		return err
	}
	log.Printf("[Config-LoadBalance] 已设置 %s 负载均衡策略: %s", kind, strategy)
	return nil
}

// GetChannelConfig 返回同一快照中的上游列表和负载均衡策略。
func (cm *ConfigManager) GetChannelConfig(kind string) ([]UpstreamConfig, string, error) {
	snapshot := cm.readSnapshot()
	cs, err := snapshot.config.channelSetFor(kind)
	if err != nil {
		return nil, "", err
	}
	return cloneUpstreamList(*cs.upstreams), *cs.loadBalance, nil
}

// LocatedChannel 保留渠道所属协议和其在配置切片中的原始下标。
type LocatedChannel struct {
	Kind     string
	Index    int
	Upstream UpstreamConfig
}

// FindChannelByID 按稳定 ID 跨协议查找。
// 返回的 Upstream 是深拷贝，调用方可以安全持有。ID 为空视为未找到。
func (cm *ConfigManager) FindChannelByID(id string) (LocatedChannel, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return LocatedChannel{}, false
	}

	located, ok := cm.readSnapshot().config.locateChannel(id)
	if ok {
		located.Upstream = *located.Upstream.Clone()
	}
	return located, ok
}

// 校验配置时只借用渠道；将结果交给外部调用方前才复制嵌套字段。
func (cfg *Config) locateChannel(id string) (LocatedChannel, bool) {
	for _, set := range cfg.channelSets() {
		if located, ok := set.findByID(id); ok {
			return located, true
		}
	}
	return LocatedChannel{}, false
}

// FindChannelByIDForKind 在指定协议内精确匹配 ID，只复制命中的渠道。
func (cm *ConfigManager) FindChannelByIDForKind(kind, id string) (LocatedChannel, bool, error) {
	snapshot := cm.readSnapshot()

	set, err := snapshot.config.channelSetFor(kind)
	if err != nil || id == "" {
		return LocatedChannel{}, false, err
	}
	located, ok := set.findByID(id)
	if ok {
		located.Upstream = *located.Upstream.Clone()
	}
	return located, ok, nil
}

// GetChannelAtIndex 只复制指定下标的渠道，保留删除占位；下标不存在时返回 nil。
func (cm *ConfigManager) GetChannelAtIndex(kind string, index int) (*UpstreamConfig, error) {
	upstream, _, err := cm.GetChannelAtIndexWithCount(kind, index)
	return upstream, err
}

// GetChannelAtIndexWithCount 返回指定下标渠道的深拷贝及该协议下的渠道总数，不克隆其余渠道。
func (cm *ConfigManager) GetChannelAtIndexWithCount(kind string, index int) (*UpstreamConfig, int, error) {
	snapshot := cm.readSnapshot()

	set, err := snapshot.config.channelSetFor(kind)
	if err != nil {
		return nil, 0, err
	}
	upstreams := *set.upstreams
	if index < 0 || index >= len(upstreams) {
		return nil, len(upstreams), nil
	}
	return upstreams[index].Clone(), len(upstreams), nil
}

func (set channelSet) findByID(id string) (LocatedChannel, bool) {
	upstreams := *set.upstreams
	index := findUpstreamIndexByID(upstreams, id)
	if index < 0 {
		return LocatedChannel{}, false
	}
	return LocatedChannel{Kind: set.kind, Index: index, Upstream: upstreams[index]}, true
}
