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
	cm.mu.RLock()
	controller := cm.admission
	cm.mu.RUnlock()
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
