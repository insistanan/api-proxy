package config

import "strings"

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
			if _, deleting := ids[channel.ID]; deleting || GetChannelStatus(&channel) == ChannelStatusDeleted {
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
	if safety.Enabled && safety.DangerousCmd.Enabled {
		cmd := safety.DangerousCmd
		if cmd.AIGate.Enabled {
			add(cmd.AIGate.ChannelID, "chat", "内容安全", "命令审核", -1)
		}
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
		if cmd.AIGate.Protocol == "decisions" || cmd.AIGate.Protocol == "systemone" {
			kinds = []string{"decisions"}
		}
		if err := check(cmd.AIGate.ChannelID, kinds, "命令审核"); err != nil {
			return err
		}
	}
	return nil
}
