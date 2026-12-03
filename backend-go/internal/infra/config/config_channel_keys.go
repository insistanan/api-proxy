// 渠道密钥操作：更新、增删和顺序调整，沿用现有失败记录与日志语义。
package config

import (
	"fmt"
	"log"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
)

// applyAPIKeysUpdate 更新密钥与历史记录；用户暂停状态只由显式状态命令恢复。
func applyAPIKeysUpdate(upstream *UpstreamConfig, index int, newAPIKeys []string, label string) bool {
	newKeys := make(map[string]bool)
	for _, key := range newAPIKeys {
		newKeys[key] = true
	}

	for _, key := range upstream.APIKeys {
		if !newKeys[key] && !slices.Contains(upstream.HistoricalAPIKeys, key) {
			upstream.HistoricalAPIKeys = append(upstream.HistoricalAPIKeys, key)
			log.Printf("[Config-Upstream] %s渠道 [%d] %s: Key %s 已移入历史列表", label, index, upstream.Name, codec.MaskAPIKey(key))
		}
	}

	var newHistoricalKeys []string
	for _, hk := range upstream.HistoricalAPIKeys {
		if !newKeys[hk] {
			newHistoricalKeys = append(newHistoricalKeys, hk)
		} else {
			log.Printf("[Config-Upstream] %s渠道 [%d] %s: Key %s 已从历史列表恢复", label, index, upstream.Name, codec.MaskAPIKey(hk))
		}
	}
	upstream.HistoricalAPIKeys = newHistoricalKeys

	shouldResetMetrics := len(upstream.APIKeys) == 1 && len(newAPIKeys) == 1 && upstream.APIKeys[0] != newAPIKeys[0]
	upstream.APIKeys = utils.DedupeStrings(newAPIKeys)
	return shouldResetMetrics
}

// removeFromSlice 将渠道替换为删除占位，保留索引稳定性。
// 渠道索引被会话路由、日志和 URL 健康缓存引用，物理删除会使这些状态错绑到后续渠道。
func removeFromSlice(upstreams []UpstreamConfig, index int, label string) ([]UpstreamConfig, *UpstreamConfig, error) {
	if index < 0 || index >= len(upstreams) {
		return upstreams, nil, fmt.Errorf("%w: %s 上游索引 %d", ErrChannelNotFound, label, index)
	}
	if GetChannelStatus(&upstreams[index]) == ChannelStatusDeleted {
		return upstreams, nil, fmt.Errorf("%w: %s 上游索引 %d（已删除）", ErrChannelNotFound, label, index)
	}
	removed := upstreams[index]
	for ownerIndex := range upstreams {
		if ownerIndex == index || !upstreams[ownerIndex].VisionLayerEnabled {
			continue
		}
		if removed.ID != "" && strings.TrimSpace(upstreams[ownerIndex].VisionLayerChannelID) == removed.ID {
			disableVisionLayer(&upstreams[ownerIndex])
		}
	}
	upstreams[index] = UpstreamConfig{UpstreamIdentity: UpstreamIdentity{ID: removed.ID, Name: removed.Name}, UpstreamScheduling: UpstreamScheduling{Priority: removed.Priority, Status: ChannelStatusDeleted}}
	moveChannelToStatusPoolTail(upstreams, index)
	return upstreams, &removed, nil
}

// addAPIKeyOp 向指定渠道添加 API 密钥（渠道已在配置候选中校验）
func addAPIKeyOp(upstream *UpstreamConfig, index int, apiKey string, label string) error {
	if strings.TrimSpace(apiKey) == "" || strings.ContainsAny(apiKey, "\r\n") {
		return proxyConfigErrorf("API 密钥不能为空或包含换行")
	}
	if slices.Contains(upstream.APIKeys, apiKey) {
		return &ConfigError{Message: "API密钥已存在"}
	}
	upstream.APIKeys = append(upstream.APIKeys, apiKey)

	var newHistoricalKeys []string
	for _, hk := range upstream.HistoricalAPIKeys {
		if hk != apiKey {
			newHistoricalKeys = append(newHistoricalKeys, hk)
		} else {
			log.Printf("[%s-Key] 上游 [%d] %s: Key %s 已从历史列表恢复", label, index, upstream.Name, codec.MaskAPIKey(hk))
		}
	}
	upstream.HistoricalAPIKeys = newHistoricalKeys

	log.Printf("[%s-Key] 已添加API密钥到上游 [%d] %s", label, index, upstream.Name)
	return nil
}

// removeAPIKeyOp 从指定渠道删除 API 密钥（渠道已在配置候选中校验）
func removeAPIKeyOp(upstream *UpstreamConfig, index int, apiKey string, label string) error {
	keys := upstream.APIKeys
	i := slices.Index(keys, apiKey)
	if i < 0 {
		return &ConfigError{Message: "API密钥不存在"}
	}
	upstream.APIKeys = append(keys[:i], keys[i+1:]...)

	if !slices.Contains(upstream.HistoricalAPIKeys, apiKey) {
		upstream.HistoricalAPIKeys = append(upstream.HistoricalAPIKeys, apiKey)
		log.Printf("[%s-Key] 上游 [%d] %s: Key %s 已移入历史列表", label, index, upstream.Name, codec.MaskAPIKey(apiKey))
	}

	log.Printf("[%s-Key] 已从上游 [%d] %s 删除API密钥", label, index, upstream.Name)
	return nil
}

func moveAPIKey(keys []string, apiKey string, toTop bool) error {
	index := slices.Index(keys, apiKey)
	if index < 0 {
		return proxyConfigErrorf("API密钥不存在")
	}
	if toTop {
		copy(keys[1:index+1], keys[:index])
		keys[0] = apiKey
		return nil
	}
	copy(keys[index:], keys[index+1:])
	keys[len(keys)-1] = apiKey
	return nil
}
