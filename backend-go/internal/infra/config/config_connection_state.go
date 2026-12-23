package config

import (
	"maps"
	"slices"
	"strings"
)

// ForBaseURL 绑定一次 URL×Key 候选的地址；字段集合仍是只读视图。
// 清除备用地址，避免候选失效后由 GetEffectiveBaseURL 悄悄跳到另一身份。
// 需要修改嵌套配置的请求构建方必须先 Clone。
func (u UpstreamConfig) ForBaseURL(address string) UpstreamConfig {
	u.BaseURL = address
	u.BaseURLs = nil
	return u
}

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
func (u *UpstreamConfig) normalizeConnectionState() bool {
	if len(u.DisabledBaseURLs) == 0 && len(u.DisabledAPIKeys) == 0 && len(u.APIKeyNames) == 0 {
		return false
	}
	var disabledURLs []string
	for _, configured := range u.GetConfiguredBaseURLs() {
		if u.isBaseURLDisabled(configured) {
			disabledURLs = append(disabledURLs, configured)
		}
	}
	disabledKeys := connectionSubset(u.DisabledAPIKeys, u.APIKeys)
	names := make(map[string]string, len(u.APIKeyNames))
	for _, key := range u.APIKeys {
		if name := strings.TrimSpace(u.APIKeyNames[key]); name != "" {
			names[key] = name
		}
	}
	changed := !slices.Equal(u.DisabledBaseURLs, disabledURLs) || !slices.Equal(u.DisabledAPIKeys, disabledKeys) || !maps.Equal(u.APIKeyNames, names)
	u.DisabledBaseURLs, u.DisabledAPIKeys, u.APIKeyNames = disabledURLs, disabledKeys, names
	return changed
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
