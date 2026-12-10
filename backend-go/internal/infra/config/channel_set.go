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

// =============================================================================
// 通用 CRUD 方法（以 messages 版为行为基准，参数化 kind）
// =============================================================================

// AddChannel 添加指定协议的上游。
// chat/images 版额外做了 DefaultModel TrimSpace，此处统一对所有 kind 做（对 messages 无害）。
func (cm *ConfigManager) AddChannel(kind string, up UpstreamConfig) (AddedUpstream, error) {
	if up.BuiltinProvider != "" {
		return AddedUpstream{}, proxyConfigErrorf("不能通过普通接口创建内置免费渠道")
	}
	var result AddedUpstream
	var label, name string
	err := cm.mutateChannelSet(kind, func(candidate *Config, cs *channelSet) error {
		up.DefaultModel = strings.TrimSpace(up.DefaultModel)
		if kind == "images" {
			up.ResponsesModel = strings.TrimSpace(up.ResponsesModel)
		}
		var err error
		result, err = addValidatedUpstreamOp(candidate, cs, up)
		if err == nil {
			label, name = cs.name, (*cs.upstreams)[result.Index].Name
		}
		return err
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
	err := cm.mutateChannelSet(kind, func(candidate *Config, cs *channelSet) error {
		upstreams := *cs.upstreams
		if err := rejectBuiltinChannel(upstreams, index); err != nil {
			return err
		}
		if updates.ExpectedChannelID != nil && (*updates.ExpectedChannelID == "" || upstreams[index].ID != *updates.ExpectedChannelID) {
			return ErrChannelIdentityConflict
		}
		var err error
		shouldReset, err = applyCommonUpdatesToList(candidate, cs, index, updates)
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
		if upstream.ID != "" {
			candidate.detachVisionLayers(map[string]struct{}{upstream.ID: {}})
		}
		removed, label = *upstream, cs.name
		// 以占位记录保留索引，避免会话路由和健康状态错绑后续渠道。
		*upstream = UpstreamConfig{
			UpstreamIdentity:   UpstreamIdentity{ID: removed.ID, Name: removed.Name},
			UpstreamScheduling: UpstreamScheduling{Priority: removed.Priority, Status: ChannelStatusDeleted},
		}
		moveChannelToStatusPoolTail(upstreams, index)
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

// CurrentChannelForModel 返回当前活跃渠道（指定模型）。
func (cm *ConfigManager) CurrentChannelForModel(kind string, model string) (*UpstreamConfig, int, error) {
	snapshot := cm.readSnapshot()

	cs, err := snapshot.config.channelSetFor(kind)
	if err != nil {
		return nil, -1, err
	}
	return getFirstActiveWithIndexForModel(*cs.upstreams, *cs.pools, cs.name, model)
}

// MoveAPIKeyToBottomForKind 将指定渠道类型的 API 密钥移到底部。
func (cm *ConfigManager) MoveAPIKeyToBottomForKind(kind string, index int, apiKey string) error {
	return cm.MoveChannelKeyBottom(kind, index, apiKey)
}

// GetCurrentUpstreamWithIndexForModelForKind 返回指定渠道类型的当前活跃渠道（指定模型）。
func (cm *ConfigManager) GetCurrentUpstreamWithIndexForModelForKind(kind string, model string) (*UpstreamConfig, int, error) {
	return cm.CurrentChannelForModel(kind, model)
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
