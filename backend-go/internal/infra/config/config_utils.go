package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/atomicfile"
)

// ============== 工具函数 ==============

const (
	ChannelStatusActive     = "active"
	ChannelStatusSuspended  = "suspended"
	ChannelStatusDisabled   = "disabled"
	ChannelStatusDeprecated = "deprecated"
	ChannelStatusDeleted    = "deleted"

	temporaryChannelTTL       = 24 * time.Hour
	deprecatedChannelTTL      = 72 * time.Hour
	channelLifecycleTick      = time.Hour
	deprecatedCleanupInterval = 12 * time.Hour
)

// deduplicateBaseURLs 去重 BaseURLs；完整请求地址按原文比较，保留末尾路径差异。
func deduplicateBaseURLs(urls []string, useFullURL ...bool) []string {
	if len(urls) <= 1 {
		return urls
	}
	seen := make(map[string]struct{}, len(urls))
	result := make([]string, 0, len(urls))
	for _, url := range urls {
		normalized := strings.TrimRight(url, "/#")
		if len(useFullURL) > 0 && useFullURL[0] {
			normalized = url
		}
		if _, exists := seen[normalized]; !exists {
			seen[normalized] = struct{}{}
			result = append(result, url)
		}
	}
	return result
}

// validateLoadBalanceStrategy 验证负载均衡策略
func validateLoadBalanceStrategy(strategy string) error {
	if strategy != "failover" {
		return &ConfigError{Message: "无效的负载均衡策略: " + strategy}
	}
	return nil
}

// ErrConfigConflict 表示候选基于的配置版本已失效。
var ErrConfigConflict = errors.New("配置版本冲突")

// ConfigError 配置错误。
type ConfigError struct {
	Message string
	Cause   error
}

func (e *ConfigError) Unwrap() error { return e.Cause }

func (e *ConfigError) Error() string {
	return e.Message
}

// IsConfigError 判断错误链中是否包含配置校验错误。
func IsConfigError(err error) bool {
	var target *ConfigError
	return errors.As(err, &target)
}

// IsCommittedError 判断配置提交错误是否已过提交点（文件已完成原子替换，
// 内存快照与磁盘一致）。调用方（管理 API、助手动作等）不得把该错误按
// "未提交"重试——一次新增会被重试成两次；应读取实际状态并向用户表达
// "已提交但收尾失败"（R3）。
func IsCommittedError(err error) bool {
	return atomicfile.IsCommitted(err)
}

// ============== 模型重定向 ==============

// redirectModelList 模型重定向（返回模型列表，支持多个备选）
// 返回：[]string 重定向后的模型列表（如果没有映射则返回包含原模型的列表）
//
// 模型名按客户端发来的原样参与匹配，不对任何形式的后缀做特殊处理：
// 需要区分同一别名的不同变体时，把完整名字（含变体标记）直接配成 ModelMapping 的键。
func redirectModelList(model string, upstream *UpstreamConfig) []string {
	_, targets := matchModelMapping(model, upstream)
	return targets
}

// matchModelMapping 按模型重定向规则匹配请求模型，返回命中的源模型键与目标模型列表。
// 未命中任何规则时源模型键为空串，目标列表为原模型（空模型返回 nil）。
// 与 ModelMappingChannels 的查找共用同一套匹配逻辑，保证"目标模型"与"目标渠道"
// 始终来自同一条规则。
// 配置了 ModelMappingOrder 时按其顺序匹配（越靠前优先级越高，"*" 只是普通规则，
// 可被拖到任意位置）；未配置时沿用遗留语义："*" 优先，其次精确，再按源名长度模糊匹配。
func matchModelMapping(model string, upstream *UpstreamConfig) (string, []string) {
	model = strings.TrimSpace(model)
	if len(upstream.ModelMapping) == 0 {
		if model == "" {
			return "", nil
		}
		return "", []string{model}
	}

	// 显式顺序配置：按用户排列的规则顺序匹配，先命中先生效。
	// "*" 在顺序配置里只是普通规则，必须显式匹配任意模型（含空模型）。
	if len(upstream.ModelMappingOrder) > 0 {
		for _, source := range upstream.ModelMappingOrder {
			targets, ok := upstream.ModelMapping[source]
			if !ok || len(targets) == 0 {
				continue
			}
			if source == "*" || model == source ||
				(model != "" && (strings.Contains(model, source) || strings.Contains(source, model))) {
				return source, targets
			}
		}
		if model == "" {
			return "", nil
		}
		return "", []string{model}
	}

	// 遗留配置（无顺序信息）："*" 是任意源模型规则，配置后所有模型请求都使用它的
	// 目标模型列表。必须排在空模型早退之前——内部调用自动模式（空模型）下，只配
	// "*" 兜底映射的透传渠道也要能解析出模型，否则会被误判"解析不出模型"而整体跳过。
	if mapped, ok := upstream.ModelMapping["*"]; ok && len(mapped) > 0 {
		return "*", mapped
	}
	if model == "" {
		return "", nil
	}

	// 1. 精确匹配模型名
	if mapped, ok := upstream.ModelMapping[model]; ok && len(mapped) > 0 {
		return model, mapped
	}

	// 2. 模糊匹配：按源模型长度从长到短排序，确保最长匹配优先
	// 例如：同时配置 "codex" 和 "gpt-5.1-codex" 时，"gpt-5.1-codex" 应该先匹配
	type mapping struct {
		source string
		target []string
	}
	mappings := make([]mapping, 0, len(upstream.ModelMapping))
	for source, target := range upstream.ModelMapping {
		mappings = append(mappings, mapping{source, target})
	}
	// 按源模型长度降序排序；长度相同按字典序稳定处理，避免 Go map 遍历导致请求间结果漂移。
	sort.Slice(mappings, func(i, j int) bool {
		if len(mappings[i].source) != len(mappings[j].source) {
			return len(mappings[i].source) > len(mappings[j].source)
		}
		return mappings[i].source < mappings[j].source
	})

	for _, m := range mappings {
		if strings.Contains(model, m.source) || strings.Contains(m.source, model) {
			if len(m.target) > 0 {
				return m.source, m.target
			}
		}
	}

	return "", []string{model}
}

// ResolveUpstreamModelTargets 解析模型的目标列表，并为每个目标给出显式指定的目标渠道稳定 ID。
// 返回的两个切片等长：channelIDs[i] 为空串表示该目标沿用本渠道。
// DefaultModel 生效时整体覆盖映射，此时不存在按目标指定渠道的语义，全部返回空串。
func ResolveUpstreamModelTargets(model string, upstream *UpstreamConfig) ([]string, []string) {
	if upstream == nil {
		return []string{strings.TrimSpace(model)}, []string{""}
	}
	if strings.TrimSpace(upstream.DefaultModel) != "" {
		return []string{strings.TrimSpace(upstream.DefaultModel)}, []string{""}
	}
	source, targets := matchModelMapping(model, upstream)
	channelIDs := make([]string, len(targets))
	if source == "" || len(upstream.ModelMappingChannels) == 0 {
		return targets, channelIDs
	}
	perSource := upstream.ModelMappingChannels[source]
	for i, target := range targets {
		channelIDs[i] = perSource[target]
	}
	return targets, channelIDs
}

// ConfiguredModelOptions 返回可选的明确模型名，排除仅用于匹配的通配表达式。
func ConfiguredModelOptions(upstream *UpstreamConfig) []string {
	models := make(map[string]struct{})
	if model := strings.TrimSpace(upstream.DefaultModel); model != "" {
		models[model] = struct{}{}
	}
	for source, targets := range upstream.ModelMapping {
		if source != "*" && !strings.ContainsAny(source, "*?[") {
			models[source] = struct{}{}
		}
		for _, target := range targets {
			if model := strings.TrimSpace(target); model != "" {
				models[model] = struct{}{}
			}
		}
	}
	options := make([]string, 0, len(models))
	for model := range models {
		options = append(options, model)
	}
	sort.Strings(options)
	return options
}

// redirectModel 模型重定向（返回第一个匹配的模型）
func redirectModel(model string, upstream *UpstreamConfig) string {
	models := redirectModelList(model, upstream)
	if len(models) > 0 {
		return models[0]
	}
	return model
}

func ResolveUpstreamModel(model string, upstream *UpstreamConfig) string {
	model = strings.TrimSpace(model)

	if upstream == nil {
		return model
	}
	if strings.TrimSpace(upstream.DefaultModel) != "" {
		return strings.TrimSpace(upstream.DefaultModel)
	}

	return redirectModel(model, upstream)
}

// ResolveUpstreamModelList 解析上游模型列表（支持多个备选）
func ResolveUpstreamModelList(model string, upstream *UpstreamConfig) []string {
	model = strings.TrimSpace(model)

	if upstream == nil {
		return []string{model}
	}
	if strings.TrimSpace(upstream.DefaultModel) != "" {
		return []string{strings.TrimSpace(upstream.DefaultModel)}
	}

	return redirectModelList(model, upstream)
}

// ============== 渠道状态与优先级辅助函数 ==============

// GetChannelStatus 获取渠道状态（带默认值处理）
func GetChannelStatus(upstream *UpstreamConfig) string {
	if upstream.Status == "" {
		return "active"
	}
	return upstream.Status
}

// GetChannelPriority 获取渠道优先级（带默认值处理）
func GetChannelPriority(upstream *UpstreamConfig, index int) int {
	if upstream.Priority == 0 {
		return index + 1
	}
	return upstream.Priority
}

func IsChannelSchedulable(upstream *UpstreamConfig) bool {
	status := GetChannelStatus(upstream)
	return status != ChannelStatusDisabled && status != ChannelStatusDeprecated && status != ChannelStatusDeleted
}

// IsChannelInPromotion 检查渠道是否处于促销期
func IsChannelInPromotion(upstream *UpstreamConfig) bool {
	// 次数用完会同时清除截止时间；时间到期则立即结束，不能被剩余次数续期。
	if upstream.PromotionUntil != nil {
		return time.Now().Before(*upstream.PromotionUntil)
	}
	return upstream.PromotionCount > 0
}

func normalizeChannelStatus(status string) (string, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	switch status {
	case "", ChannelStatusActive:
		return ChannelStatusActive, nil
	case ChannelStatusSuspended, ChannelStatusDisabled, ChannelStatusDeprecated, ChannelStatusDeleted:
		return status, nil
	default:
		return "", fmt.Errorf("无效的状态: %s (允许值: active, suspended, disabled, deprecated)", status)
	}
}

func prepareUpstreamLifecycle(upstream *UpstreamConfig, now time.Time) {
	if upstream == nil {
		return
	}
	if upstream.Status == "" {
		upstream.Status = ChannelStatusActive
	}
	if upstream.Status == ChannelStatusDeprecated {
		upstream.Temporary = false
		upstream.TemporaryUntil = nil
		if upstream.DeprecatedAt == nil {
			deprecatedAt := now
			upstream.DeprecatedAt = &deprecatedAt
		}
		return
	}
	if upstream.Status == ChannelStatusDeleted {
		upstream.Temporary = false
		upstream.TemporaryUntil = nil
		upstream.PromotionUntil = nil
		upstream.PromotionCount = 0
		return
	}
	if upstream.Temporary {
		if upstream.TemporaryUntil == nil {
			until := now.Add(temporaryChannelTTL)
			upstream.TemporaryUntil = &until
		}
	} else {
		upstream.TemporaryUntil = nil
	}
	if upstream.Status != ChannelStatusDeprecated {
		upstream.DeprecatedAt = nil
	}
}

func setUpstreamStatus(upstream *UpstreamConfig, status string, now time.Time) error {
	if GetChannelStatus(upstream) == ChannelStatusDeleted {
		return ErrChannelNotFound
	}
	if strings.TrimSpace(status) == "" || strings.EqualFold(strings.TrimSpace(status), ChannelStatusDeleted) {
		return proxyConfigErrorf("状态不能为空；删除渠道请使用删除命令")
	}
	normalized, err := normalizeChannelStatus(status)
	if err != nil {
		return err
	}
	if normalized == ChannelStatusActive && len(upstream.APIKeys) == 0 {
		return proxyConfigErrorf("渠道尚未配置 API 密钥，无法启用")
	}
	upstream.Status = normalized
	if normalized == ChannelStatusDeprecated {
		upstream.Temporary = false
		upstream.TemporaryUntil = nil
		if upstream.DeprecatedAt == nil {
			deprecatedAt := now
			upstream.DeprecatedAt = &deprecatedAt
		}
	} else {
		upstream.DeprecatedAt = nil
	}
	if normalized == ChannelStatusSuspended || normalized == ChannelStatusDeprecated || normalized == ChannelStatusDeleted {
		upstream.PromotionUntil = nil
		upstream.PromotionCount = 0
	}
	prepareUpstreamLifecycle(upstream, now)
	return nil
}

func reorderProblemChannelsStable(upstreams []UpstreamConfig) bool {
	ordered := make([]int, len(upstreams))
	for index := range upstreams {
		ordered[index] = index
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		left, right := ordered[i], ordered[j]
		leftScope := upstreamPriorityScope(&upstreams[left])
		rightScope := upstreamPriorityScope(&upstreams[right])
		if leftScope != rightScope {
			return leftScope < rightScope
		}
		leftPool := channelStatusPool(&upstreams[left])
		rightPool := channelStatusPool(&upstreams[right])
		if leftPool != rightPool {
			return leftPool < rightPool
		}
		leftPriority := GetChannelPriority(&upstreams[left], left)
		rightPriority := GetChannelPriority(&upstreams[right], right)
		if leftPriority != rightPriority {
			return leftPriority < rightPriority
		}
		return left < right
	})
	changed := false
	poolPriorities := make(map[string]int)
	for _, index := range ordered {
		scope := upstreamPriorityScope(&upstreams[index])
		poolPriorities[scope]++
		wanted := poolPriorities[scope]
		if upstreams[index].Priority != wanted {
			changed = true
			upstreams[index].Priority = wanted
		}
	}
	return changed
}

func insertClonedUpstream(upstreams []UpstreamConfig, index int, now time.Time) ([]UpstreamConfig, error) {
	if index < 0 || index >= len(upstreams) {
		return nil, fmt.Errorf("无效的上游索引: %d", index)
	}
	clone := *upstreams[index].Clone()
	clone.ID = newUpstreamID()
	clone.Name = clone.Name + " - 副本"
	clone.PromotionUntil = nil
	clone.PromotionCount = 0
	if clone.Status == ChannelStatusDeprecated {
		clone.Status = ChannelStatusDisabled
		clone.DeprecatedAt = nil
	}
	prepareUpstreamLifecycle(&clone, now)

	normalizeUpstreamPriorities(upstreams)
	targetPriority := GetChannelPriority(&upstreams[index], index)
	clone.Priority = targetPriority + 1
	next := append([]UpstreamConfig(nil), upstreams...)
	for i := range next {
		if upstreamPriorityScope(&next[i]) == upstreamPriorityScope(&clone) && next[i].Priority > targetPriority {
			next[i].Priority++
		}
	}
	next = append(next, clone)
	return next, nil
}

func sameTimePtr(a *time.Time, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}

func lifecycleMetadataChanged(before UpstreamConfig, after UpstreamConfig) bool {
	return before.Status != after.Status ||
		before.PromotionCount != after.PromotionCount ||
		!sameTimePtr(before.PromotionUntil, after.PromotionUntil) ||
		before.Temporary != after.Temporary ||
		!sameTimePtr(before.TemporaryUntil, after.TemporaryUntil) ||
		!sameTimePtr(before.DeprecatedAt, after.DeprecatedAt)
}

func applyChannelLifecycle(upstream UpstreamConfig, now time.Time, cleanupDeprecated bool) (UpstreamConfig, bool) {
	before := upstream
	prepareUpstreamLifecycle(&upstream, now)
	if upstream.PromotionUntil != nil && !now.Before(*upstream.PromotionUntil) {
		upstream.PromotionUntil = nil
		upstream.PromotionCount = 0
	}
	if upstream.Temporary && upstream.TemporaryUntil != nil && !now.Before(*upstream.TemporaryUntil) {
		upstream.Status = ChannelStatusDeprecated
		upstream.Temporary = false
		upstream.TemporaryUntil = nil
		upstream.DeprecatedAt = &now
	}
	if cleanupDeprecated && upstream.Status == ChannelStatusDeprecated && upstream.DeprecatedAt != nil && now.Sub(*upstream.DeprecatedAt) > deprecatedChannelTTL {
		upstream.Status = ChannelStatusDeleted
		upstream.Temporary = false
		upstream.TemporaryUntil = nil
		upstream.PromotionUntil = nil
		upstream.PromotionCount = 0
	}
	return upstream, lifecycleMetadataChanged(before, upstream)
}

// ============== UpstreamConfig 方法 ==============

// Clone 深拷贝 UpstreamConfig（用于避免并发修改问题）
// 在多 BaseURL failover 场景下，需要临时修改 BaseURL 字段，
// 使用深拷贝可避免并发请求之间的竞态条件
func (u *UpstreamConfig) Clone() *UpstreamConfig {
	cloned := *u // 浅拷贝
	cloned.EffectiveConcurrency = cloneEffectiveConcurrency(u.EffectiveConcurrency)
	cloned.DisabledBaseURLs = slices.Clone(u.DisabledBaseURLs)
	cloned.DisabledAPIKeys = slices.Clone(u.DisabledAPIKeys)
	cloned.APIKeyNames = maps.Clone(u.APIKeyNames)

	// 深拷贝切片字段
	if u.BaseURLs != nil {
		cloned.BaseURLs = make([]string, len(u.BaseURLs))
		copy(cloned.BaseURLs, u.BaseURLs)
	}
	if u.APIKeys != nil {
		cloned.APIKeys = make([]string, len(u.APIKeys))
		copy(cloned.APIKeys, u.APIKeys)
	}
	if u.HistoricalAPIKeys != nil {
		cloned.HistoricalAPIKeys = make([]string, len(u.HistoricalAPIKeys))
		copy(cloned.HistoricalAPIKeys, u.HistoricalAPIKeys)
	}
	if u.ModelMapping != nil {
		cloned.ModelMapping = make(map[string][]string, len(u.ModelMapping))
		for k, v := range u.ModelMapping {
			cloned.ModelMapping[k] = make([]string, len(v))
			copy(cloned.ModelMapping[k], v)
		}
	}
	if u.ModelMappingOrder != nil {
		cloned.ModelMappingOrder = make([]string, len(u.ModelMappingOrder))
		copy(cloned.ModelMappingOrder, u.ModelMappingOrder)
	}
	if u.ModelMappingChannels != nil {
		cloned.ModelMappingChannels = make(map[string]map[string]string, len(u.ModelMappingChannels))
		for source, targets := range u.ModelMappingChannels {
			cloned.ModelMappingChannels[source] = maps.Clone(targets)
		}
	}
	if u.ImagesExtraParams != nil {
		cloned.ImagesExtraParams = maps.Clone(u.ImagesExtraParams)
	}
	if u.ExtraParams != nil {
		cloned.ExtraParams = maps.Clone(u.ExtraParams)
	}
	if u.PromotionUntil != nil {
		t := *u.PromotionUntil
		cloned.PromotionUntil = &t
	}
	if u.TemporaryUntil != nil {
		t := *u.TemporaryUntil
		cloned.TemporaryUntil = &t
	}
	if u.DeprecatedAt != nil {
		t := *u.DeprecatedAt
		cloned.DeprecatedAt = &t
	}
	return &cloned
}

// GetEffectiveBaseURL 获取当前应使用的 BaseURL（纯 failover 模式）
// 优先使用 BaseURL 字段（支持调用方临时覆盖），否则从 BaseURLs 数组获取
func (u *UpstreamConfig) GetEffectiveBaseURL() string {
	// 优先使用 BaseURL（可能被调用方临时设置用于指定本次请求的 URL）
	if u.BaseURL != "" && !u.isBaseURLDisabled(u.BaseURL) {
		return u.BaseURL
	}

	if urls := u.GetAllBaseURLs(); len(urls) > 0 {
		return urls[0]
	}

	return ""
}

// GetAllBaseURLs 返回启用的地址，人工禁用项不参与请求或探测。
func (u *UpstreamConfig) GetAllBaseURLs() []string {
	return enabledConnections(u.GetConfiguredBaseURLs(), u.DisabledBaseURLs)
}
