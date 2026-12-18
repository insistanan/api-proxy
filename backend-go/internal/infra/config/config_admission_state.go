package config

import "insistanan/api-proxy/internal/infra/upstreamcontrol"

// UpstreamAdmissionState 读取整个共享组合的占用，包含其他渠道和辅助推理。
type UpstreamAdmissionState struct {
	BaseURL  string `json:"baseUrl"`
	Protocol string `json:"protocol"`
	KeyIndex int    `json:"keyIndex"`
	upstreamcontrol.State
}

func (cm *ConfigManager) ChannelAdmission(upstream *UpstreamConfig) []UpstreamAdmissionState {
	controller := cm.readSnapshot().admission
	result := make([]UpstreamAdmissionState, 0)
	if controller == nil {
		return result
	}
	seen := make(map[upstreamcontrol.Identity]bool)
	for _, baseURL := range upstream.GetAllBaseURLs() {
		for index, key := range upstream.APIKeys {
			id := upstreamIdentity(upstream, baseURL, key)
			if seen[id] {
				continue
			}
			seen[id] = true
			if state, ok := controller.State(id); ok {
				result = append(result, UpstreamAdmissionState{BaseURL: baseURL, Protocol: id.Protocol, KeyIndex: index, State: state})
			}
		}
	}
	return result
}

// SkipUpstreamCooldown 按仪表盘快照中的一次性标识解除共享冷却。
func (cm *ConfigManager) SkipUpstreamCooldown(cooldownID string) bool {
	controller := cm.readSnapshot().admission
	return controller != nil && controller.SkipCooldown(cooldownID)
}

func (cm *ConfigManager) SearchAdmission(ch SearchChannel) upstreamcontrol.State {
	controller := cm.readSnapshot().admission
	if controller == nil {
		return upstreamcontrol.State{}
	}
	state, _ := controller.State(ch.identity())
	return state
}
