package config

import (
	"crypto/rand"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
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

// 渠道密钥操作：更新、增删和顺序调整，沿用现有失败记录与日志语义。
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

// 渠道顺序与生命周期：状态分组、促销和优先级调整。
// reorderOp 重新排序渠道优先级（调用方必须持锁）
func reorderOp(upstreams []UpstreamConfig, order []int, label string) error {
	if len(order) == 0 {
		return proxyConfigErrorf("排序数组不能为空")
	}
	seen := make([]bool, len(upstreams))
	for _, idx := range order {
		if idx < 0 || idx >= len(upstreams) || upstreams[idx].Status == ChannelStatusDeleted {
			return fmt.Errorf("%w: 渠道索引 %d", ErrChannelNotFound, idx)
		}
		if seen[idx] {
			return proxyConfigErrorf("重复的渠道索引: %d", idx)
		}
		seen[idx] = true
	}
	applyChannelOrder(upstreams, order, seen)
	log.Printf("[Config-Reorder] 已更新 %s 渠道优先级顺序 (%d 个显式渠道，%d 个总渠道)", label, len(order), len(upstreams))
	return nil
}

// 排序和跨分组拖动都只提交可见渠道，未提交的渠道保留原相对顺序。
func applyChannelOrder(upstreams []UpstreamConfig, order []int, seen []bool) {
	all := make([]int, len(order), len(upstreams))
	copy(all, order)
	for index := range upstreams {
		if !seen[index] {
			all = append(all, index)
		}
	}
	sortChannelIndexes(upstreams, all[len(order):])
	assignChannelPriorities(upstreams, all)
}

func moveChannelToStatusPoolTail(upstreams []UpstreamConfig, targetIndex int) {
	ordered := make([]int, 0, len(upstreams)-1)
	for index := range upstreams {
		if index != targetIndex && upstreamPriorityScope(&upstreams[index]) == upstreamPriorityScope(&upstreams[targetIndex]) {
			ordered = append(ordered, index)
		}
	}
	sortChannelIndexes(upstreams, ordered)
	// 先把目标放在尾部，再稳定分组；它在目标状态分组中仍排最后。
	ordered = append(ordered, targetIndex)
	sort.SliceStable(ordered, func(i, j int) bool {
		return channelStatusPool(&upstreams[ordered[i]]) < channelStatusPool(&upstreams[ordered[j]])
	})
	for priority, index := range ordered {
		upstreams[index].Priority = priority + 1
	}
}

func sortChannelIndexes(upstreams []UpstreamConfig, indexes []int) {
	sort.SliceStable(indexes, func(i, j int) bool {
		left, right := indexes[i], indexes[j]
		leftPriority, rightPriority := upstreams[left].Priority, upstreams[right].Priority
		if leftPriority != rightPriority {
			return leftPriority < rightPriority
		}
		return left < right
	})
}

// 每个分组独立编号；排序只改变优先级，不移动被会话与日志引用的数组位置。
func assignChannelPriorities(upstreams []UpstreamConfig, order []int) (changed bool) {
	priorities := make(map[string]int)
	for _, index := range order {
		channel := &upstreams[index]
		scope := upstreamPriorityScope(channel)
		priorities[scope]++
		if channel.Priority != priorities[scope] {
			channel.Priority = priorities[scope]
			changed = true
		}
	}
	return changed
}

func channelStatusPool(upstream *UpstreamConfig) int {
	switch upstream.Status {
	case ChannelStatusSuspended:
		return 1
	case ChannelStatusDisabled, ChannelStatusDeprecated, ChannelStatusDeleted:
		return 2
	default:
		return 0
	}
}

// setStatusOp 设置渠道状态（调用方必须持锁）
func setStatusOp(upstreams []UpstreamConfig, index int, status string, label string) error {
	if index < 0 || index >= len(upstreams) {
		return fmt.Errorf("%w: 上游索引 %d", ErrChannelNotFound, index)
	}
	previousPool := channelStatusPool(&upstreams[index])
	if err := setUpstreamStatus(&upstreams[index], status, time.Now()); err != nil {
		return err
	}
	if previousPool != channelStatusPool(&upstreams[index]) {
		moveChannelToStatusPoolTail(upstreams, index)
	}
	finalStatus := upstreams[index].Status
	if finalStatus == "suspended" || finalStatus == "deprecated" {
		log.Printf("[Config-Status] 已清除渠道 [%d] %s 的促销期", index, upstreams[index].Name)
	}
	log.Printf("[Config-Status] 已设置 %s 渠道 [%d] %s 状态为: %s", label, index, upstreams[index].Name, finalStatus)
	return nil
}

// setPromotionOp 设置渠道促销期（调用方必须持锁）
func setPromotionOp(upstreams []UpstreamConfig, index int, duration time.Duration, count int, label string) error {
	if index < 0 || index >= len(upstreams) {
		return fmt.Errorf("%w: 上游索引 %d", ErrChannelNotFound, index)
	}
	upstream := &upstreams[index]
	if duration < 0 || count < 0 {
		return proxyConfigErrorf("促销时长和次数不能为负数")
	}
	upstream.PromotionUntil = nil
	upstream.PromotionCount = count
	if duration > 0 {
		until := time.Now().Add(duration)
		upstream.PromotionUntil = &until
	}
	if duration > 0 || count > 0 {
		log.Printf("[Config-Promotion] 已设置 %s 渠道 [%d] %s 促销限制: 时长=%v, 次数=%d", label, index, upstream.Name, duration, count)
	} else {
		log.Printf("[Config-Promotion] 已清除 %s 渠道 [%d] %s 的促销期", label, index, upstream.Name)
	}
	return nil
}
