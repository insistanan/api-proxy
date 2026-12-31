// 渠道更新：在候选快照上应用字段变更，并保留原子提交前的校验顺序。
package config

import (
	"strings"
	"time"
)

// A nil patch field preserves the previous value; explicit zero values still apply.
func assignWhenSet[T any](destination, value *T) {
	if value != nil {
		*destination = *value
	}
}

func assignTrimmedWhenSet(destination, value *string) {
	if value != nil {
		*destination = strings.TrimSpace(*value)
	}
}

// applyChannelBasicUpdates 应用身份、地址、模型映射与代理等基础字段。
// 返回 API Keys 变更是否要求重置指标。
func applyChannelBasicUpdates(upstream *UpstreamConfig, index int, updates UpstreamUpdate, label string) (bool, error) {
	assignWhenSet(&upstream.MaxBranchConcurrency, updates.MaxBranchConcurrency)
	if updates.CacheKeepalive != nil {
		upstream.CacheKeepalive = *updates.CacheKeepalive
		if !upstream.CacheKeepalive.Enabled {
			upstream.CacheKeepalivePaused = false
		}
	}
	if updates.CacheKeepalivePaused != nil {
		if *updates.CacheKeepalivePaused && !upstream.CacheKeepalive.Enabled {
			return false, proxyConfigErrorf("渠道未开启缓存保活")
		}
		upstream.CacheKeepalivePaused = *updates.CacheKeepalivePaused
	}
	assignWhenSet(&upstream.MaxConcurrency, updates.MaxConcurrency)
	assignTrimmedWhenSet(&upstream.ClientIdentityMode, updates.ClientIdentityMode)
	assignTrimmedWhenSet(&upstream.StreamMode, updates.StreamMode)
	assignWhenSet(&upstream.Name, updates.Name)
	assignTrimmedWhenSet(&upstream.PoolID, updates.PoolID)
	if updates.BaseURL != nil {
		upstream.BaseURL = *updates.BaseURL
		if updates.BaseURLs == nil {
			upstream.BaseURLs = nil
		}
	}
	assignWhenSet(&upstream.UseFullURL, updates.UseFullURL)
	if updates.BaseURLs != nil {
		upstream.BaseURLs = deduplicateBaseURLs(updates.BaseURLs, upstream.UseFullURL)
	}
	if updates.DisabledBaseURLs != nil {
		upstream.DisabledBaseURLs = updates.DisabledBaseURLs
	}
	if updates.DisabledAPIKeys != nil {
		upstream.DisabledAPIKeys = updates.DisabledAPIKeys
	}
	if updates.ServiceType != nil && *updates.ServiceType != upstream.ServiceType {
		upstream.GPTFastMode, upstream.ClaudeFastMode, upstream.PersistentMode = "", "", ""
	}
	assignWhenSet(&upstream.ServiceType, updates.ServiceType)
	assignTrimmedWhenSet(&upstream.ResponsesModel, updates.ResponsesModel)
	if updates.ExtraParams != nil {
		upstream.ExtraParams = updates.ExtraParams
	}
	if updates.ImagesExtraParams != nil {
		upstream.ImagesExtraParams = updates.ImagesExtraParams
	}
	assignWhenSet(&upstream.ImagesForceNonStream, updates.ImagesForceNonStream)
	assignTrimmedWhenSet(&upstream.ImagesOutputFormat, updates.ImagesOutputFormat)
	assignWhenSet(&upstream.ImagesFrameCount, updates.ImagesFrameCount)
	assignWhenSet(&upstream.ImagesFrameDurationMS, updates.ImagesFrameDurationMS)
	assignWhenSet(&upstream.EmbeddingsDimensions, updates.EmbeddingsDimensions)
	assignWhenSet(&upstream.Description, updates.Description)
	assignWhenSet(&upstream.Website, updates.Website)
	shouldResetMetrics := false
	if updates.APIKeys != nil {
		shouldResetMetrics = applyAPIKeysUpdate(upstream, index, updates.APIKeys, label)
	}
	if updates.APIKeyNames != nil {
		upstream.APIKeyNames = updates.APIKeyNames
	}
	if updates.ModelMapping != nil {
		upstream.ModelMapping = normalizeModelMapping(updates.ModelMapping)
		// 顺序与映射一起整体替换：未传顺序时视为遗留配置，按旧语义匹配。
		upstream.ModelMappingOrder = normalizeModelMappingOrder(updates.ModelMappingOrder, upstream.ModelMapping)
	}
	// 映射整体替换时，以请求的目标渠道登记为准，未传则清空。
	if updates.ModelMapping != nil || updates.ModelMappingChannels != nil {
		upstream.ModelMappingChannels = normalizeModelMappingChannels(updates.ModelMappingChannels, upstream.ModelMapping)
	}
	assignTrimmedWhenSet(&upstream.DefaultModel, updates.DefaultModel)
	assignWhenSet(&upstream.InsecureSkipVerify, updates.InsecureSkipVerify)
	assignWhenSet(&upstream.ProxyMode, updates.ProxyMode)
	assignWhenSet(&upstream.ProxyURL, updates.ProxyURL)
	normalizeUpstreamProxyConfig(upstream)
	return shouldResetMetrics, nil
}

// applyChannelOpsUpdates 应用调度与生命周期字段。
// 返回状态变更是否要求重置指标；状态非法时返回错误。
func applyChannelOpsUpdates(upstream *UpstreamConfig, updates UpstreamUpdate) (bool, error) {
	shouldResetMetrics := false
	assignWhenSet(&upstream.Priority, updates.Priority)
	if updates.Status != nil {
		if err := setUpstreamStatus(upstream, *updates.Status, time.Now()); err != nil {
			return false, err
		}
		// 编辑表单显式设为活跃时，也需要解除独立于配置状态的运行时熔断。
		if upstream.Status == ChannelStatusActive {
			shouldResetMetrics = true
		}
	}
	if updates.PromotionUntil != nil {
		upstream.PromotionUntil = updates.PromotionUntil
	}
	assignWhenSet(&upstream.PromotionCount, updates.PromotionCount)
	assignWhenSet(&upstream.LowQuality, updates.LowQuality)
	assignWhenSet(&upstream.Ignore429, updates.Ignore429)
	if updates.VisionCapable != nil {
		upstream.VisionCapable = *updates.VisionCapable
		if *updates.VisionCapable {
			upstream.VisionLayerEnabled = false
			upstream.VisionLayerChannelID = ""
			upstream.VisionLayerModel = ""
		}
	}
	assignWhenSet(&upstream.ExcludeFromConversation, updates.ExcludeFromConversation)
	if updates.VisionLayerEnabled != nil {
		upstream.VisionLayerEnabled = *updates.VisionLayerEnabled
		if *updates.VisionLayerEnabled {
			upstream.VisionCapable = false
		} else {
			upstream.VisionLayerChannelID = ""
			upstream.VisionLayerModel = ""
		}
	}
	assignTrimmedWhenSet(&upstream.VisionLayerChannelID, updates.VisionLayerChannelID)
	assignTrimmedWhenSet(&upstream.VisionLayerModel, updates.VisionLayerModel)
	assignWhenSet(&upstream.Temporary, updates.Temporary)
	if updates.TemporaryUntil != nil {
		upstream.TemporaryUntil = updates.TemporaryUntil
	}
	if updates.DeprecatedAt != nil {
		upstream.DeprecatedAt = updates.DeprecatedAt
	}
	prepareUpstreamLifecycle(upstream, time.Now())
	return shouldResetMetrics, nil
}

// 推理选项和协议约束在完整候选上统一校验。
func applyChannelReasoningUpdates(upstream *UpstreamConfig, updates UpstreamUpdate) {
	assignWhenSet(&upstream.InjectDummyThoughtSignature, updates.InjectDummyThoughtSignature)
	assignWhenSet(&upstream.StripThoughtSignature, updates.StripThoughtSignature)
	assignWhenSet(&upstream.IncludeHistoryThinking, updates.IncludeHistoryThinking)
	assignWhenSet(&upstream.DisablePromptCacheInjection, updates.DisablePromptCacheInjection)
	assignWhenSet(&upstream.DisablePromptCacheKey, updates.DisablePromptCacheKey)
	assignWhenSet(&upstream.RequireReasoningContent, updates.RequireReasoningContent)
	assignWhenSet(&upstream.ReasoningOutputMode, updates.ReasoningOutputMode)
	assignWhenSet(&upstream.ReasoningEffort, updates.ReasoningEffort)
	assignTrimmedWhenSet(&upstream.GPTFastMode, updates.GPTFastMode)
	assignTrimmedWhenSet(&upstream.ClaudeFastMode, updates.ClaudeFastMode)
	assignTrimmedWhenSet(&upstream.PersistentMode, updates.PersistentMode)
	assignWhenSet(&upstream.ParseEmbeddedReasoning, updates.ParseEmbeddedReasoning)
	assignWhenSet(&upstream.EnablePreviousResponseID, updates.EnablePreviousResponseID)
}

// applyCommonUpdatesToList 在独立候选上更新渠道，失败时由调用方丢弃候选。
func applyCommonUpdatesToList(cs *channelSet, index int, updates UpstreamUpdate) (bool, error) {
	upstreams := *cs.upstreams
	upstream := &upstreams[index]
	// 这两种矛盾会在应用字段或重排时消失，必须在写入候选前拒绝。
	if updates.Priority != nil && *updates.Priority < 1 {
		return false, proxyConfigErrorf("渠道优先级必须为正整数")
	}
	if updates.VisionCapable != nil && *updates.VisionCapable && updates.VisionLayerEnabled != nil && *updates.VisionLayerEnabled {
		return false, proxyConfigErrorf("渠道不能同时标记为支持图片理解并启用图片理解层")
	}
	previousStatus, previousScope := channelStatusPool(upstream), upstreamPriorityScope(upstream)
	resetFromKeys, err := applyChannelBasicUpdates(upstream, index, updates, cs.name)
	if err != nil {
		return false, err
	}
	if updates.PoolID != nil {
		if err := ValidateChannelPoolAssignment(*cs.pools, upstream.PoolID); err != nil {
			return false, err
		}
	}
	resetFromStatus, err := applyChannelOpsUpdates(upstream, updates)
	if err != nil {
		return false, err
	}
	applyChannelReasoningUpdates(upstream, updates)
	if previousStatus != channelStatusPool(upstream) {
		moveChannelToStatusPoolTail(upstreams, index)
	}
	if previousScope != upstreamPriorityScope(upstream) || updates.Priority != nil {
		normalizeUpstreamPriorities(upstreams)
	}
	// 局部更新可能带入调用方的切片、映射和时间指针，只隔离本次编辑的渠道。
	*upstream = *upstream.Clone()
	return resetFromKeys || resetFromStatus, nil
}
