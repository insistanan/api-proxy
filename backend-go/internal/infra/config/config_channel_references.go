package config

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
)

func validateLifecycleReferences(cfg *Config, updated *channelSet) error {
	if err := validateSafetyChannelReferences(cfg); err != nil {
		return err
	}
	if err := validateAllVisionLayerConfigs(cfg); err != nil {
		return err
	}
	return validateAllModelMappingChannels(*updated.upstreams)
}

// validateAllVisionLayerConfigs 在同一配置快照中校验跨渠道引用。
func validateAllVisionLayerConfigs(cfg *Config) error {
	for _, set := range cfg.channelSets() {
		upstreams := *set.upstreams
		for index := range upstreams {
			owner := &upstreams[index]
			if owner.Status == ChannelStatusDeleted {
				continue
			}
			if err := validateVisionLayerConfig(cfg, set.kind, index, owner); err != nil {
				return fmt.Errorf("渠道 %q 配置无效: %w", owner.Name, err)
			}
		}
	}
	return nil
}

func validateVisionLayerConfig(cfg *Config, ownerKind string, ownerIndex int, owner *UpstreamConfig) error {
	if owner.VisionCapable && owner.VisionLayerEnabled {
		return fmt.Errorf("渠道不能同时标记为支持图片理解并启用图片理解层")
	}
	if !owner.VisionLayerEnabled {
		return nil
	}
	targetID := strings.TrimSpace(owner.VisionLayerChannelID)
	if targetID == "" {
		return fmt.Errorf("启用图片理解层后必须选择图片理解渠道")
	}
	target, ok := cfg.locateChannel(targetID)
	if !ok {
		return fmt.Errorf("图片理解渠道 %q 不存在", targetID)
	}
	if target.Kind == ownerKind && target.Index == ownerIndex {
		return fmt.Errorf("图片理解渠道不能选择当前渠道自身")
	}
	if target.Upstream.Status == ChannelStatusDeleted {
		return fmt.Errorf("所选渠道 %q 已删除", target.Upstream.Name)
	}
	if !target.Upstream.VisionCapable {
		return fmt.Errorf("所选渠道 %q 未标记为支持图片理解", target.Upstream.Name)
	}
	// 只有四个会话协议内的公用纯图片理解渠道可跨协议使用。
	if target.Kind != ownerKind {
		if IsConversationChannelKind(ownerKind) && IsConversationChannelKind(target.Kind) && target.Upstream.ExcludeFromConversation {
			return nil
		}
		return fmt.Errorf("图片理解渠道 %q 属于其他协议，只有公用纯图片理解渠道可跨协议使用", target.Upstream.Name)
	}
	// 同协议内：公用纯图片理解渠道不受分组限制，其余渠道必须同分组。
	if target.Upstream.ExcludeFromConversation {
		return nil
	}
	if target.Upstream.PoolID != owner.PoolID {
		return fmt.Errorf("图片理解渠道必须位于当前分组或公用纯图片理解池")
	}
	return nil
}

func normalizeModelMapping(mapping map[string][]string) map[string][]string {
	if mapping == nil {
		return nil
	}

	normalized := make(map[string][]string, len(mapping))
	// 原始源名去空格后可能合并，按原始键排序以保持目标优先级稳定。
	for _, rawSource := range slices.Sorted(maps.Keys(mapping)) {
		source := strings.TrimSpace(rawSource)
		if source == "" {
			continue
		}
		targets := mapping[rawSource]
		seen := make(map[string]struct{}, len(targets)+len(normalized[source]))
		for _, target := range normalized[source] {
			seen[target] = struct{}{}
		}
		for _, target := range targets {
			target = strings.TrimSpace(target)
			if target == "" {
				continue
			}
			if _, exists := seen[target]; exists {
				continue
			}
			seen[target] = struct{}{}
			normalized[source] = append(normalized[source], target)
		}
	}
	return normalized
}

// normalizeModelMappingOrder 按已归一化的模型映射修剪源键顺序：
// 只保留映射中仍存在的键并去重，映射里有而顺序里没有的键按字典序追加到末尾。
// 返回 nil 表示没有需要持久化的顺序信息（映射为空或顺序为空）。
func normalizeModelMappingOrder(order []string, mapping map[string][]string) []string {
	if len(mapping) == 0 || len(order) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(order))
	seen := make(map[string]struct{}, len(order))
	for _, rawSource := range order {
		source := strings.TrimSpace(rawSource)
		if _, exists := seen[source]; exists {
			continue
		}
		if _, exists := mapping[source]; !exists {
			continue
		}
		seen[source] = struct{}{}
		normalized = append(normalized, source)
	}
	for _, source := range slices.Sorted(maps.Keys(mapping)) {
		if _, exists := seen[source]; !exists {
			normalized = append(normalized, source)
		}
	}
	return normalized
}

// normalizeModelMappingChannels 丢弃空渠道 ID 和已不在模型映射中的目标渠道登记。
func normalizeModelMappingChannels(channels map[string]map[string]string, mapping map[string][]string) map[string]map[string]string {
	if len(channels) == 0 || len(mapping) == 0 {
		return nil
	}

	normalized := make(map[string]map[string]string)
	for rawSource, rawTargets := range channels {
		source := strings.TrimSpace(rawSource)
		targets, ok := mapping[source]
		if source == "" || !ok {
			continue
		}
		allowed := make(map[string]struct{}, len(targets))
		for _, target := range targets {
			allowed[target] = struct{}{}
		}
		for rawTarget, rawChannelID := range rawTargets {
			target := strings.TrimSpace(rawTarget)
			channelID := strings.TrimSpace(rawChannelID)
			if _, exists := allowed[target]; !exists || channelID == "" {
				continue
			}
			if normalized[source] == nil {
				normalized[source] = make(map[string]string)
			}
			normalized[source][target] = channelID
		}
	}
	if len(normalized) == 0 {
		return nil
	}
	return normalized
}

// validateAllModelMappingChannels 校验所有渠道的映射目标渠道引用。
func validateAllModelMappingChannels(upstreams []UpstreamConfig) error {
	for index := range upstreams {
		if upstreams[index].Status == ChannelStatusDeleted {
			continue
		}
		if err := validateModelMappingChannels(upstreams, index); err != nil {
			return fmt.Errorf("渠道 %q 配置无效: %w", upstreams[index].Name, err)
		}
	}
	return nil
}

// validateModelMappingChannels 校验单个渠道的映射目标渠道：目标必须存在、不能是自身、不能已删除。
// 同协议由数组归属保证（只在同一 kind 的切片内查找）。单跳不需要在此校验：运行时目标渠道
// 以替换后的单一映射执行，自身的 ModelMappingChannels 不参与解析，结构上不可能递归。
func validateModelMappingChannels(upstreams []UpstreamConfig, ownerIndex int) error {
	owner := &upstreams[ownerIndex]
	for source, targets := range owner.ModelMappingChannels {
		for target, targetID := range targets {
			targetIndex := findUpstreamIndexByID(upstreams, targetID)
			if targetIndex < 0 {
				return fmt.Errorf("映射 %q -> %q 指定的目标渠道 %q 不存在", source, target, targetID)
			}
			if targetIndex == ownerIndex {
				return fmt.Errorf("映射 %q -> %q 不能指定当前渠道自身", source, target)
			}
			if upstreams[targetIndex].Status == ChannelStatusDeleted {
				return fmt.Errorf("映射 %q -> %q 指定的目标渠道 %q 已删除", source, target, upstreams[targetIndex].Name)
			}
		}
	}
	return nil
}

// findUpstreamIndexByID 在同一切片内按稳定渠道 ID 查找下标，未找到返回 -1。
func findUpstreamIndexByID(upstreams []UpstreamConfig, id string) int {
	for index := range upstreams {
		if upstreams[index].ID == id {
			return index
		}
	}
	return -1
}

// 返回不能随删除自动解除的业务引用，供预览与维护策略解释阻塞原因。
func (cfg *Config) blockingChannelDependents(ids map[string]struct{}) []VisionLayerDependent {
	var result []VisionLayerDependent
	add := func(id, kind, name, feature string, index int) {
		if _, found := ids[id]; found {
			result = append(result, VisionLayerDependent{Kind: kind, Index: index, Name: name, Feature: feature, Blocking: true})
		}
	}
	for _, set := range cfg.channelSets() {
		for index, channel := range *set.upstreams {
			if _, deleting := ids[channel.ID]; deleting || channel.Status == ChannelStatusDeleted {
				continue
			}
			for _, targets := range channel.ModelMappingChannels {
				for _, id := range targets {
					add(id, set.kind, channel.Name, "模型映射", index)
				}
			}
		}
	}
	if cfg.Settings.AI.Enabled {
		add(cfg.Settings.AI.ChannelID, cfg.Settings.AI.Protocol, "全局 AI", "默认渠道", -1)
	}
	safety := cfg.Settings.ContentSafety
	gate := safety.DangerousCmd.AIGate
	if safety.Enabled && safety.DangerousCmd.Enabled && gate.Enabled {
		add(gate.ChannelID, cmp.Or(gate.Protocol, "chat"), "内容安全", "命令审核", -1)
	}
	return result
}

func validateSafetyChannelReferences(cfg *Config) error {
	global := cfg.Settings.AI
	if global.Enabled && strings.TrimSpace(global.ChannelID) != "" {
		set, err := cfg.channelSetFor(global.Protocol)
		if err != nil {
			return err
		}
		found := false
		for _, channel := range *set.upstreams {
			if channel.ID == global.ChannelID && IsChannelSchedulable(&channel) && len(channel.APIKeys) > 0 {
				found = true
				break
			}
		}
		if !found {
			return proxyConfigErrorf("全局 AI 引用的渠道 %q 不存在或不可用，请先解除引用", global.ChannelID)
		}
	}
	safety := cfg.Settings.ContentSafety
	if !safety.Enabled || !safety.DangerousCmd.Enabled {
		return nil
	}
	check := func(id string, kinds []string, feature string) error {
		if strings.TrimSpace(id) == "" {
			return nil // AI 闸门允许从对应协议池自动选择。
		}
		for _, kind := range kinds {
			set, err := cfg.channelSetFor(kind)
			if err != nil {
				return err
			}
			for _, channel := range *set.upstreams {
				if channel.ID == id && IsChannelSchedulable(&channel) && len(channel.APIKeys) > 0 {
					return nil
				}
			}
		}
		return proxyConfigErrorf("%s 引用的渠道 %q 不存在或不可用，请先解除引用", feature, id)
	}
	cmd := safety.DangerousCmd
	if cmd.AIGate.Enabled {
		kinds := conversationChannelKinds
		if cmd.AIGate.Protocol == "decisions" {
			kinds = []string{"decisions"}
		}
		if err := check(cmd.AIGate.ChannelID, kinds, "命令审核"); err != nil {
			return err
		}
	}
	return nil
}
