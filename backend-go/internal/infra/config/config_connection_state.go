package config

import (
	"slices"
	"strings"
)

// GetConfiguredBaseURLs 返回包括禁用项的完整配置，供校验及管理使用。
func (u *UpstreamConfig) GetConfiguredBaseURLs() []string {
	if len(u.BaseURLs) > 0 {
		return u.BaseURLs
	}
	if u.BaseURL != "" {
		return []string{u.BaseURL}
	}
	return nil
}

func enabledConnections(values, disabled []string) []string {
	if len(disabled) == 0 {
		return values
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		if !slices.Contains(disabled, value) {
			result = append(result, value)
		}
	}
	return result
}

// HasEnabledConnections 表示渠道具备可请求的地址和凭据，全部禁用时不参与恢复探测。
func (u *UpstreamConfig) HasEnabledConnections() bool {
	return u != nil && hasEnabledConnection(u.GetConfiguredBaseURLs(), u.DisabledBaseURLs) && hasEnabledConnection(u.APIKeys, u.DisabledAPIKeys)
}

func hasEnabledConnection(values, disabled []string) bool {
	for _, value := range values {
		if !slices.Contains(disabled, value) {
			return true
		}
	}
	return false
}

func (u *UpstreamConfig) isBaseURLDisabled(address string) bool {
	for _, disabled := range u.DisabledBaseURLs {
		if address == disabled || (!u.UseFullURL && strings.TrimRight(address, "/#") == strings.TrimRight(disabled, "/#")) {
			return true
		}
	}
	return false
}

// GetEnabledAPIKeys 不会把人工禁用的密钥作为失败恢复或强制探测候选。
func (u *UpstreamConfig) GetEnabledAPIKeys() []string {
	return enabledConnections(u.APIKeys, u.DisabledAPIKeys)
}

// normalizeConnectionState 清理已经删除的条目的状态；排序不影响状态归属。
func (u *UpstreamConfig) normalizeConnectionState() {
	var disabledURLs []string
	for _, configured := range u.GetConfiguredBaseURLs() {
		if u.isBaseURLDisabled(configured) {
			disabledURLs = append(disabledURLs, configured)
		}
	}
	u.DisabledBaseURLs = disabledURLs
	u.DisabledAPIKeys = connectionSubset(u.DisabledAPIKeys, u.APIKeys)
}

func connectionSubset(values, configured []string) []string {
	var result []string
	for _, value := range values {
		if slices.Contains(configured, value) && !slices.Contains(result, value) {
			result = append(result, value)
		}
	}
	return result
}
