package llmgate

import (
	"fmt"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/infra/config"
)

// 已知入口池的自动选渠复用普通分组与兜底路由，实际模型不必在渠道中重复登记。
// 未指定入口池的通用内部调用仍须按模型配置限制跨池候选。
func (c *Caller) restrictResolvedModelChannels(channelID string, prompt *Prompt) error {
	if prompt.ModelMode != ModelResolved {
		return nil
	}
	model := strings.TrimSpace(prompt.Model)
	if model == "" {
		return fmt.Errorf("内部调用缺少实际模型")
	}
	if prompt.ChannelKind != "" && (channelID == "" || prompt.AllowUnlistedModel) {
		return nil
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
