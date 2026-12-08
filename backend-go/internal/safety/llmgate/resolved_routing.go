package llmgate

import (
	"fmt"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
)

// 已解析模型不会再经过映射，必须按实际目标筛选渠道，不能把任意非空默认模型当作匹配。
func (c *Caller) restrictResolvedModelChannels(channelID string, prompt *Prompt) error {
	if !prompt.ResolvedModel {
		return nil
	}
	model := strings.TrimSpace(prompt.Model)
	if model == "" {
		return fmt.Errorf("内部调用缺少实际模型")
	}
	kinds, err := protocolKinds(prompt.Protocol)
	if err != nil {
		return err
	}
	matched := false
	for _, kind := range kinds {
		if channelID != "" && prompt.ChannelKind != "" && prompt.ChannelKind != kind {
			continue
		}
		upstreams, _, err := c.CfgManager.GetChannelConfig(string(kind))
		if err != nil {
			return err
		}
		configured := configuredResolvedModelChannels(upstreams, model)
		for _, upstream := range upstreams {
			if channelID != "" && channelID != upstream.ID {
				continue
			}
			if configured[upstream.ID] {
				if channelID != "" || !slices.Contains(prompt.ExcludedChannels, ChannelRef{Kind: kind, ID: upstream.ID}) {
					matched = true
				}
				continue
			}
			if channelID != "" {
				return fmt.Errorf("渠道 %q 未配置实际模型 %q", upstream.Name, model)
			}
			prompt.ExcludedChannels = append(prompt.ExcludedChannels, ChannelRef{Kind: kind, ID: upstream.ID})
		}
	}
	if !matched {
		return fmt.Errorf("没有配置实际模型 %q 的可选内部调用渠道", model)
	}
	return nil
}

func configuredResolvedModelChannels(upstreams []config.UpstreamConfig, model string) map[string]bool {
	matched := make(map[string]bool)
	for _, upstream := range upstreams {
		if strings.TrimSpace(upstream.DefaultModel) == model {
			matched[upstream.ID] = true
		}
		for source, targets := range upstream.ModelMapping {
			for _, target := range targets {
				if strings.TrimSpace(target) != model {
					continue
				}
				id := upstream.ModelMappingChannels[source][target]
				if id == "" {
					id = upstream.ID
				}
				matched[id] = true
			}
		}
	}
	return matched
}
