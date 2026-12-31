package config

import "time"

// ChannelDTO 是渠道管理接口的共享响应结构，字段和 JSON 名称构成稳定管理契约。
type ChannelDTO struct {
	CacheKeepalive              CacheKeepaliveConfig         `json:"cacheKeepalive"`
	CacheKeepalivePaused        bool                         `json:"cacheKeepalivePaused"`
	MaxConcurrency              int                          `json:"maxConcurrency"`
	MaxBranchConcurrency        int                          `json:"maxBranchConcurrency"`
	EffectiveConcurrency        []EffectiveConcurrencyLimit  `json:"effectiveConcurrency"`
	ClientIdentityMode          string                       `json:"clientIdentityMode"`
	StreamMode                  string                       `json:"streamMode"`
	GPTFastMode                 string                       `json:"gptFastMode"`
	ClaudeFastMode              string                       `json:"claudeFastMode"`
	PersistentMode              string                       `json:"persistentMode"`
	ID                          string                       `json:"id"`
	PoolID                      string                       `json:"poolId"`
	Index                       int                          `json:"index"`
	Name                        string                       `json:"name"`
	ServiceType                 string                       `json:"serviceType"`
	BaseURL                     string                       `json:"baseUrl"`
	BaseURLs                    []string                     `json:"baseUrls"`
	UseFullURL                  bool                         `json:"useFullUrl"`
	APIKeys                     []string                     `json:"apiKeys"`
	APIKeyNames                 map[string]string            `json:"apiKeyNames"`
	DisabledBaseURLs            []string                     `json:"disabledBaseUrls"`
	DisabledAPIKeys             []string                     `json:"disabledApiKeys"`
	BuiltinProvider             string                       `json:"builtinProvider"`
	Description                 string                       `json:"description"`
	Website                     string                       `json:"website"`
	InsecureSkipVerify          bool                         `json:"insecureSkipVerify"`
	ProxyMode                   string                       `json:"proxyMode"`
	ProxyURL                    string                       `json:"proxyUrl"`
	ModelMapping                map[string][]string          `json:"modelMapping"`
	ModelMappingOrder           []string                     `json:"modelMappingOrder"`
	ModelMappingChannels        map[string]map[string]string `json:"modelMappingChannels"`
	DefaultModel                string                       `json:"defaultModel"`
	ResponsesModel              string                       `json:"responsesModel"`
	ExtraParams                 map[string]string            `json:"extraParams"`
	ImagesExtraParams           map[string]string            `json:"imagesExtraParams"`
	ImagesForceNonStream        bool                         `json:"imagesForceNonStream"`
	ImagesOutputFormat          string                       `json:"imagesOutputFormat"`
	ImagesFrameCount            int                          `json:"imagesFrameCount"`
	ImagesFrameDurationMS       int                          `json:"imagesFrameDurationMs"`
	EmbeddingsDimensions        int                          `json:"embeddingsDimensions"`
	Latency                     any                          `json:"latency"`
	Status                      string                       `json:"status"`
	Priority                    int                          `json:"priority"`
	PromotionUntil              *time.Time                   `json:"promotionUntil"`
	PromotionCount              int                          `json:"promotionCount"`
	Temporary                   bool                         `json:"temporary,omitempty"`
	TemporaryUntil              *time.Time                   `json:"temporaryUntil,omitempty"`
	DeprecatedAt                *time.Time                   `json:"deprecatedAt,omitempty"`
	LowQuality                  bool                         `json:"lowQuality"`
	Ignore429                   bool                         `json:"ignore429"`
	VisionCapable               bool                         `json:"visionCapable"`
	ExcludeFromConversation     bool                         `json:"excludeFromConversation"`
	DisablePromptCacheInjection bool                         `json:"disablePromptCacheInjection"`
	DisablePromptCacheKey       bool                         `json:"disablePromptCacheKey"`
	ReasoningOutputMode         string                       `json:"reasoningOutputMode"`
	ReasoningEffort             string                       `json:"reasoningEffort"`
	ParseEmbeddedReasoning      bool                         `json:"parseEmbeddedReasoning"`
	RequireReasoningContent     bool                         `json:"requireReasoningContent"`
	VisionLayerEnabled          bool                         `json:"visionLayerEnabled"`
	VisionLayerChannelID        string                       `json:"visionLayerChannelId"`
	VisionLayerModel            string                       `json:"visionLayerModel"`
	InjectDummyThoughtSignature bool                         `json:"injectDummyThoughtSignature"`
	StripThoughtSignature       bool                         `json:"stripThoughtSignature"`
	Kind                        string                       `json:"kind,omitempty"`
}

// ChannelToDTO 将渠道配置转换为管理响应，并隐藏内置渠道的凭据。
func ChannelToDTO(up *UpstreamConfig, index int) ChannelDTO {
	keys := up.APIKeys
	if keys == nil || up.BuiltinProvider != "" {
		keys = []string{}
	}
	reasoningOutputMode := up.ReasoningOutputMode
	if reasoningOutputMode == "" {
		reasoningOutputMode = "preserve"
	}
	reasoningEffort := up.ReasoningEffort
	if reasoningEffort == "" {
		reasoningEffort = "inherit"
	}
	return ChannelDTO{
		CacheKeepalive: up.CacheKeepalive, CacheKeepalivePaused: up.CacheKeepalivePaused,
		MaxConcurrency: up.MaxConcurrency, MaxBranchConcurrency: up.MaxBranchConcurrency,
		EffectiveConcurrency: up.EffectiveConcurrency, ClientIdentityMode: up.ClientIdentityMode,
		GPTFastMode: up.GPTFastMode, ClaudeFastMode: up.ClaudeFastMode, PersistentMode: up.PersistentMode,
		StreamMode: up.StreamMode, ID: up.ID, PoolID: up.PoolID, Index: index, Name: up.Name,
		ServiceType: up.ServiceType, BaseURL: up.BaseURL, BaseURLs: up.BaseURLs, UseFullURL: up.UseFullURL,
		APIKeys: keys, APIKeyNames: up.APIKeyNames, DisabledBaseURLs: up.DisabledBaseURLs,
		DisabledAPIKeys: up.DisabledAPIKeys, BuiltinProvider: up.BuiltinProvider, Description: up.Description,
		Website: up.Website, InsecureSkipVerify: up.InsecureSkipVerify,
		ProxyMode: up.ProxyMode, ProxyURL: up.ProxyURL,
		ModelMapping: up.ModelMapping, ModelMappingOrder: up.ModelMappingOrder,
		ModelMappingChannels: up.ModelMappingChannels, DefaultModel: up.DefaultModel, ResponsesModel: up.ResponsesModel,
		ExtraParams: up.ExtraParams, ImagesExtraParams: up.ImagesExtraParams,
		ImagesForceNonStream: up.ImagesForceNonStream, ImagesOutputFormat: up.ImagesOutputFormat,
		ImagesFrameCount: up.ImagesFrameCount, ImagesFrameDurationMS: up.ImagesFrameDurationMS,
		EmbeddingsDimensions: up.EmbeddingsDimensions, Latency: nil, Status: up.Status,
		Priority: up.Priority, PromotionUntil: up.PromotionUntil, PromotionCount: up.PromotionCount,
		Temporary: up.Temporary, TemporaryUntil: up.TemporaryUntil, DeprecatedAt: up.DeprecatedAt,
		LowQuality: up.LowQuality, Ignore429: up.Ignore429, VisionCapable: up.VisionCapable,
		ExcludeFromConversation: up.ExcludeFromConversation, DisablePromptCacheInjection: up.DisablePromptCacheInjection,
		DisablePromptCacheKey: up.DisablePromptCacheKey, ReasoningOutputMode: reasoningOutputMode,
		ReasoningEffort: reasoningEffort, ParseEmbeddedReasoning: up.ParseEmbeddedReasoning,
		RequireReasoningContent: up.RequireReasoningContent, VisionLayerEnabled: up.VisionLayerEnabled,
		VisionLayerChannelID: up.VisionLayerChannelID, VisionLayerModel: up.VisionLayerModel,
		InjectDummyThoughtSignature: up.InjectDummyThoughtSignature, StripThoughtSignature: up.StripThoughtSignature,
	}
}

// ChannelListToDTO 跳过已删除渠道，同时保留原切片下标供前端定位。
func ChannelListToDTO(list []UpstreamConfig) []ChannelDTO {
	out := make([]ChannelDTO, 0, len(list))
	for i := range list {
		if list[i].Status != ChannelStatusDeleted {
			out = append(out, ChannelToDTO(&list[i], i))
		}
	}
	return out
}
