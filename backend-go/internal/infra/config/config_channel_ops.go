package config

import (
	"crypto/rand"
	"fmt"
	"log"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/utils"
)

// AddedUpstream 记录新增渠道的稳定标识和当前位置。
type AddedUpstream struct {
	ID    string
	Index int
}

// MarkPromptCacheKeyUnsupported 记录渠道不支持 OpenAI prompt_cache_key。
// channelType 使用内部渠道类型：messages、responses、gemini、chat、images。
// 调用方已经从上游的明确参数校验错误中确认该能力，故需要立即持久化，避免后续请求重复探测。
func (cm *ConfigManager) MarkPromptCacheKeyUnsupported(channelType, upstreamID string) error {
	return cm.markChannelCapability(channelType, upstreamID, "缓存键", "不支持 prompt_cache_key，已自动禁用", func(upstream *UpstreamConfig) *bool {
		return &upstream.DisablePromptCacheKey
	})
}

// MarkReasoningContentRequired 记录渠道会拒绝缺少 reasoning_content 的 assistant 历史。
// 该能力只在收到上游明确的字段校验错误后启用；后续 Messages/Responses 请求
// 在转换阶段校验原始推理，无法恢复时明确拒绝，不能用占位思考续接。
func (cm *ConfigManager) MarkReasoningContentRequired(channelType, upstreamID string) error {
	return cm.markChannelCapability(channelType, upstreamID, "推理字段", "要求原始 reasoning_content，已自动启用严格历史校验", func(upstream *UpstreamConfig) *bool {
		return &upstream.RequireReasoningContent
	})
}

func (cm *ConfigManager) markChannelCapability(channelType, upstreamID, label, detail string, flag func(*UpstreamConfig) *bool) error {
	if strings.TrimSpace(upstreamID) == "" {
		return fmt.Errorf("无法记录%s能力：渠道 ID 为空", label)
	}

	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate := cloneConfig(cm.config)
	cs, err := candidate.channelSetFor(channelType)
	if err != nil {
		return err
	}
	upstreams := *cs.upstreams
	index := findUpstreamIndexByID(upstreams, upstreamID)
	if index < 0 {
		return fmt.Errorf("未找到渠道 ID: %s", upstreamID)
	}
	upstream := &upstreams[index]
	value := flag(upstream)
	if *value {
		return nil
	}

	*value = true
	if err := cm.saveConfigLocked(candidate); err != nil {
		return fmt.Errorf("保存渠道%s能力失败: %w", label, err)
	}
	log.Printf("[Config-ChannelCapability] 渠道 %s (%s) %s", upstream.Name, upstreamID, detail)
	return nil
}

// prepareNewUpstream 准备新增渠道的公共字段
func prepareNewUpstream(upstream *UpstreamConfig) {
	if upstream.MaxBranchConcurrency == 0 {
		upstream.MaxBranchConcurrency = DefaultBranchConcurrency
	}
	if upstream.MaxConcurrency == 0 {
		upstream.MaxConcurrency = upstreamcontrol.DefaultConcurrency
	}
	upstream.ID = strings.TrimSpace(upstream.ID)
	if upstream.ID == "" {
		upstream.ID = newUpstreamID()
	}
	if upstream.Status == "" {
		upstream.Status = ChannelStatusActive
	}
	upstream.PoolID = strings.TrimSpace(upstream.PoolID)
	if upstream.PoolID == "" {
		upstream.PoolID = DefaultChannelPoolID
	}
	prepareUpstreamLifecycle(upstream, time.Now())
	upstream.APIKeys = utils.DedupeStrings(upstream.APIKeys)
	upstream.BaseURLs = deduplicateBaseURLs(upstream.BaseURLs, upstream.UseFullURL)
	upstream.ModelMapping = normalizeModelMapping(upstream.ModelMapping)
	upstream.ModelMappingOrder = normalizeModelMappingOrder(upstream.ModelMappingOrder, upstream.ModelMapping)
	upstream.ModelMappingChannels = normalizeModelMappingChannels(upstream.ModelMappingChannels, upstream.ModelMapping)
	normalizeUpstreamProxyConfig(upstream)
}

// deletedChannel 仅保留定位信息，单删、分组删除与到期清理共用同一占位格式。
func deletedChannel(upstream *UpstreamConfig) UpstreamConfig {
	return UpstreamConfig{
		UpstreamIdentity:   UpstreamIdentity{ID: upstream.ID, Name: upstream.Name},
		UpstreamScheduling: UpstreamScheduling{Priority: upstream.Priority, Status: ChannelStatusDeleted},
	}
}

func newUpstreamID() string {
	return "ch_" + rand.Text()
}

func upstreamPriorityScope(upstream *UpstreamConfig) string {
	// 删除占位不持久化分组或视觉属性，不能参与存活渠道的排序。
	if upstream.Status == ChannelStatusDeleted {
		return "\x00deleted"
	}
	if upstream.ExcludeFromConversation {
		return "\x00public-vision"
	}
	return upstream.PoolID
}

// normalizeUpstreamPriorities 为每个渠道分组分别建立连续优先级。
func normalizeUpstreamPriorities(upstreams []UpstreamConfig) bool {
	if len(upstreams) == 0 {
		return false
	}

	order := make([]int, len(upstreams))
	changed := false
	for i := range upstreams {
		order[i] = i
		if upstreams[i].Priority <= 0 {
			upstreams[i].Priority = i + 1
			changed = true
		}
	}
	sortChannelIndexes(upstreams, order)
	return assignChannelPriorities(upstreams, order) || changed
}

func ensureUpstreamIDs(upstreams []UpstreamConfig) bool {
	changed := false
	for i := range upstreams {
		id := strings.TrimSpace(upstreams[i].ID)
		if id == "" {
			id = newUpstreamID()
		}
		if upstreams[i].ID != id {
			upstreams[i].ID = id
			changed = true
		}
	}
	return changed
}

// addUpstreamOp 新增渠道但不改变已有渠道的数组位置。
// 位置索引仍被会话、日志和 URL 健康状态使用，新增只能通过优先级置顶。
func addUpstreamOp(upstreams []UpstreamConfig, upstream UpstreamConfig) ([]UpstreamConfig, AddedUpstream) {
	prepareNewUpstream(&upstream)
	scope := upstreamPriorityScope(&upstream)
	for i := range upstreams {
		if upstreamPriorityScope(&upstreams[i]) == scope {
			upstreams[i].Priority++
		}
	}
	upstream.Priority = 1
	upstreams = append(upstreams, upstream)
	return upstreams, AddedUpstream{ID: upstream.ID, Index: len(upstreams) - 1}
}

func cloneUpstreamList(upstreams []UpstreamConfig) []UpstreamConfig {
	if upstreams == nil {
		return nil
	}
	cloned := make([]UpstreamConfig, len(upstreams))
	for index := range upstreams {
		cloned[index] = *upstreams[index].Clone()
	}
	return cloned
}
