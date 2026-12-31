package config

import (
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/protocol/codec"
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

// 渠道只有一套自定义参数语法。校验时保留解析结果，避免发布和每次请求重复解析 JSON。
func normalizeChannelParams(kind string, upstream *UpstreamConfig) (bool, error) {
	if len(upstream.ExtraParams) != 0 && !IsConversationChannelKind(kind) {
		return false, proxyConfigErrorf("通用自定义参数只能用于 Messages、Responses、Gemini 和 Chat 渠道")
	}
	if kind != "images" {
		if len(upstream.ImagesExtraParams) != 0 {
			return false, proxyConfigErrorf("图片自定义参数只能用于 Images 渠道")
		}
		if upstream.parsedExtraParams.Matches(upstream.ExtraParams) {
			return false, nil
		}
		params, parsed, err := conversion.PrepareExtraParams(upstream.ExtraParams)
		if err != nil {
			return false, err
		}
		changed := !maps.Equal(params, upstream.ExtraParams)
		upstream.ExtraParams, upstream.parsedExtraParams = params, parsed
		return changed, nil
	}
	format := strings.TrimSpace(upstream.ImagesOutputFormat)
	changed := format != upstream.ImagesOutputFormat
	upstream.ImagesOutputFormat = format
	if upstream.parsedImagesParams.Matches(upstream.ImagesExtraParams) {
		return changed, nil
	}
	params, parsed, err := conversion.PrepareImagesExtraParams(upstream.ImagesExtraParams)
	if err != nil {
		return false, err
	}
	changed = changed || !maps.Equal(params, upstream.ImagesExtraParams)
	upstream.ImagesExtraParams, upstream.parsedImagesParams = params, parsed
	return changed, nil
}

// ImagesRequestParams 返回请求独占的顶层映射；输出格式覆盖不能改写渠道快照。
func (u *UpstreamConfig) ImagesRequestParams() (map[string]any, error) {
	if u == nil || len(u.ImagesExtraParams) == 0 {
		return nil, nil
	}
	params := u.parsedImagesParams
	if !params.Matches(u.ImagesExtraParams) {
		_, parsed, err := conversion.PrepareImagesExtraParams(u.ImagesExtraParams)
		if err != nil {
			return nil, &ConfigError{Message: err.Error(), Cause: err}
		}
		params = parsed
	}
	result := make(map[string]any, len(params))
	for _, item := range params {
		result[item.Key] = item.Value
	}
	return result, nil
}

// ConversionOptions 在编排与协议边界投影快照，不向转换器暴露完整配置。
func (u *UpstreamConfig) ConversionOptions() *conversion.ConversionOptions {
	if u == nil {
		return nil
	}
	compatibility, identity := u.ResolveClientIdentity()
	return &conversion.ConversionOptions{
		ID: u.ID, Name: u.Name, BaseURL: u.GetEffectiveBaseURL(), ServiceType: u.ServiceType,
		DefaultModel: u.DefaultModel, UseFullURL: u.UseFullURL, ModelMapping: u.ModelMapping,
		IncludeHistoryThinking:      u.IncludeHistoryThinking,
		DisablePromptCacheInjection: u.DisablePromptCacheInjection, DisablePromptCacheKey: u.DisablePromptCacheKey,
		RequireReasoningContent: u.RequireReasoningContent, ParseEmbeddedReasoning: u.ParseEmbeddedReasoning,
		EnablePreviousResponseID: u.EnablePreviousResponseID,
		StripThoughtSignature:    u.StripThoughtSignature, InjectDummyThoughtSignature: u.InjectDummyThoughtSignature,
		ReasoningOutputMode: u.ReasoningOutputMode, ReasoningEffort: u.ReasoningEffort, PersistentMode: u.PersistentMode,
		ExtraParams:       u.ExtraParams,
		ParsedExtraParams: u.parsedExtraParams,
		Compatibility:     compatibility, ClientIdentity: identity,
		ResolveModel: func(model string) string { return ResolveUpstreamModel(model, u) },
		Identity:     u.RequestIdentity,
	}
}

// GetNextAPIKey 获取下一个 API 密钥（纯 failover 模式）
// apiType: 接口类型（Messages/Responses/Gemini），用于日志标签前缀
func (cm *ConfigManager) GetNextAPIKey(upstream *UpstreamConfig, failedKeys map[string]bool, apiType string) (string, error) {
	if len(upstream.APIKeys) == 0 {
		return "", fmt.Errorf("上游 %s 没有可用的API密钥", upstream.Name)
	}
	cm.failedMu.RLock()
	defer cm.failedMu.RUnlock()
	now := time.Now()
	oldestTime := now
	oldestKey := ""
	hasOldest := false
	for index, key := range upstream.APIKeys {
		if slices.Contains(upstream.DisabledAPIKeys, key) || failedKeys[key] {
			continue
		}
		failure := cm.failedKeysCache[upstream.RequestIdentity(key).Fingerprint()]
		if failure == nil || now.Sub(failure.Timestamp) >= cm.failureRecoveryTime(failure) {
			log.Printf("[%s-Key] 故障转移选择密钥 %s (%d/%d)", apiType, codec.MaskAPIKey(key), index+1, len(upstream.APIKeys))
			return key, nil
		}
		if !hasOldest || failure.Timestamp.Before(oldestTime) {
			oldestTime, oldestKey = failure.Timestamp, key
			hasOldest = true
		}
	}
	if !hasOldest {
		return "", fmt.Errorf("上游 %s 的所有API密钥都暂时不可用", upstream.Name)
	}
	log.Printf("[%s-Key] 警告: 所有密钥都失效，尝试最早失败的密钥: %s", apiType, codec.MaskAPIKey(oldestKey))
	return oldestKey, nil
}

// MarkKeyAsFailed 标记密钥失败
// apiType: 接口类型（Messages/Responses/Gemini），用于日志标签前缀
func (cm *ConfigManager) MarkKeyAsFailed(upstream *UpstreamConfig, apiKey string, apiType string) {
	cm.failedMu.Lock()
	defer cm.failedMu.Unlock()
	identity := upstream.RequestIdentity(apiKey).Fingerprint()
	if cm.failedKeysCache == nil {
		cm.failedKeysCache = make(map[string]*FailedKey)
	}
	if failure, exists := cm.failedKeysCache[identity]; exists {
		failure.FailureCount++
		failure.Timestamp = time.Now()
	} else {
		cm.failedKeysCache[identity] = &FailedKey{
			Timestamp:    time.Now(),
			FailureCount: 1,
		}
	}

	failure := cm.failedKeysCache[identity]
	log.Printf("[%s-Key] 标记API密钥失败: %s (失败次数: %d, 恢复时间: %v)",
		apiType, codec.MaskAPIKey(apiKey), failure.FailureCount, cm.failureRecoveryTime(failure))
}

// failureRecoveryTime 在持有 failedMu 时读取失败次数对应的冷却窗口。
func (cm *ConfigManager) failureRecoveryTime(failure *FailedKey) time.Duration {
	if failure.FailureCount > cm.maxFailureCount {
		return cm.keyRecoveryTime * 2
	}
	return cm.keyRecoveryTime
}

// 删除渠道后只清理无引用身份；多个渠道指向同一真实上游时共享故障记录。
func (cm *ConfigManager) pruneFailedKeysLocked() {
	cm.failedMu.Lock()
	defer cm.failedMu.Unlock()
	active := make(map[string]bool)
	for _, set := range cm.config.channelSets() {
		for _, upstream := range *set.upstreams {
			if upstream.Status == ChannelStatusDeleted {
				continue
			}
			for _, baseURL := range upstream.GetAllBaseURLs() {
				for _, key := range upstream.APIKeys {
					active[upstreamIdentity(&upstream, baseURL, key).Fingerprint()] = true
				}
			}
		}
	}
	for identity := range cm.failedKeysCache {
		if !active[identity] {
			delete(cm.failedKeysCache, identity)
		}
	}
}

// cleanupExpiredFailures 清理过期的失败记录
func (cm *ConfigManager) cleanupExpiredFailures() {
	defer cm.workers.Done()
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	for {
		select {
		case <-cm.stopChan:
			return
		case <-ticker.C:
			cm.failedMu.Lock()
			now := time.Now()
			for key, failure := range cm.failedKeysCache {
				if now.Sub(failure.Timestamp) > cm.failureRecoveryTime(failure) {
					delete(cm.failedKeysCache, key)
					log.Printf("[Config-Key] 上游身份 %s 已从失败列表中恢复", key[:12])
				}
			}
			cm.failedMu.Unlock()
		}
	}
}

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
				if upstream.Ignore429 {
					state.CooldownUntil, state.CooldownID = 0, ""
				}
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

// ConsumePromotionCount 消费促销请求次数（多 kind 共享方法）
func (cm *ConfigManager) ConsumePromotionCount(channelIndex int, channelType string) {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate := cm.config
	cs, err := candidate.channelSetFor(channelType)
	if err != nil {
		log.Printf("[Config-Promotion] 消费促销次数失败: %v", err)
		return
	}
	// 只复制促销所属列表，保持其他已发布配置共享且只读。
	list := *cs.upstreams
	if channelIndex < 0 || channelIndex >= len(list) || list[channelIndex].PromotionCount <= 0 || !IsChannelInPromotion(&list[channelIndex]) {
		return
	}
	*cs.upstreams = slices.Clone(list)
	upstream := &(*cs.upstreams)[channelIndex]
	upstream.PromotionCount--
	if upstream.PromotionCount == 0 {
		upstream.PromotionUntil = nil
		log.Printf("[Config-Promotion] %s渠道 [%d] %s 促销次数已用完，自动清除促销状态", channelType, channelIndex, upstream.Name)
	}
	cm.config = candidate
	cm.publishReadSnapshotLocked()
}

// 外部配置重载不消耗运行中的额度；稳定 ID 消失或显式设置时间促销时不再继承。
func inheritRuntimePromotions(next *Config, current Config) {
	active := make(map[string]UpstreamConfig)
	for _, set := range current.channelSets() {
		for _, channel := range *set.upstreams {
			if channel.PromotionCount > 0 && IsChannelInPromotion(&channel) {
				active[channel.ID] = channel
			}
		}
	}
	for _, set := range next.channelSets() {
		for i := range *set.upstreams {
			channel := &(*set.upstreams)[i]
			previous, ok := active[channel.ID]
			if ok && channel.PromotionUntil == nil && channel.Status != ChannelStatusDeleted {
				channel.PromotionCount = previous.PromotionCount
				channel.PromotionUntil = previous.PromotionUntil
			}
		}
	}
}
