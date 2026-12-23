package config

import "time"

// 本文件按域拆分 UpstreamConfig 的平铺字段。所有子结构都以匿名内嵌方式
// 进入 UpstreamConfig / UpstreamUpdate：字段访问与对外 JSON 键保持不变，
// 仅用于让类型定义按职责分组。

// UpstreamIdentity 渠道身份、连接与凭据。
type UpstreamIdentity struct {
	ID                 string   `json:"id,omitempty"`     // 稳定渠道标识，避免数组位置变化影响关联状态
	PoolID             string   `json:"poolId,omitempty"` // 所属渠道分组；空值迁移到兜底分组
	Name               string   `json:"name,omitempty"`
	Description        string   `json:"description,omitempty"`
	Website            string   `json:"website,omitempty"`
	BuiltinProvider    string   `json:"builtinProvider,omitempty"`
	ServiceType        string   `json:"serviceType"`                 // gemini、openai、claude、responses，按入口校验可用类型
	BaseURL            string   `json:"baseUrl"`                     //
	BaseURLs           []string `json:"baseUrls,omitempty"`          // 多 BaseURL 支持（failover 模式）
	UseFullURL         bool     `json:"useFullUrl,omitempty"`        // 使用完整请求地址，不自动追加版本号和接口路径
	APIKeys            []string `json:"apiKeys"`                     //
	DisabledBaseURLs   []string `json:"disabledBaseUrls,omitempty"`  // 保留地址，仅从候选中排除
	DisabledAPIKeys    []string `json:"disabledApiKeys,omitempty"`   // 保留密钥，不参与故障转移
	HistoricalAPIKeys  []string `json:"historicalApiKeys,omitempty"` // 历史 API Key（用于统计聚合，换 Key 后保留旧 Key 的统计数据）
	InsecureSkipVerify bool     `json:"insecureSkipVerify,omitempty"`
	ProxyMode          string   `json:"proxyMode,omitempty"` // inherit（继承全局）、direct（直连）、custom（独立代理）
	ProxyURL           string   `json:"proxyUrl,omitempty"`
	// ClientIdentityMode 渠道显式身份；inherit 表示读取所属入口协议的全局身份。
	ClientIdentityMode string `json:"clientIdentityMode,omitempty"`
	// StreamMode 仅控制对话上游；客户端交付方式仍由原请求决定。
	StreamMode string `json:"streamMode,omitempty"` // inherit、stream、non_stream
	// APIKeyNames 按密钥关联可选名称，不参与选路或认证。
	APIKeyNames map[string]string `json:"apiKeyNames,omitempty"`
}

// UpstreamScheduling 调度、状态、促销与并发。
type UpstreamScheduling struct {
	MaxBranchConcurrency int `json:"maxBranchConcurrency"` // 渠道同时处理的独立分支上限，默认 3
	// MaxConcurrency 保存用户设置的并发上限。生效上限和实际上游协议
	// 在发布配置时计算，不写入配置文件。
	MaxConcurrency          int                         `json:"maxConcurrency"` // URL、协议、Key 相同的配置共享最小上限
	EffectiveConcurrency    []EffectiveConcurrencyLimit `json:"-"`              // 仅管理接口输出
	Priority                int                         `json:"priority"`       // 渠道优先级（数字越小优先级越高，默认按索引）
	Status                  string                      `json:"status"`         // active、suspended、disabled、deprecated、deleted
	PromotionUntil          *time.Time                  `json:"promotionUntil,omitempty"`
	PromotionCount          int                         `json:"promotionCount,omitempty"`
	LowQuality              bool                        `json:"lowQuality,omitempty"`
	ExcludeFromConversation bool                        `json:"excludeFromConversation,omitempty"` // 不参与常规对话调度
	Temporary               bool                        `json:"temporary,omitempty"`               // 临时渠道：到期后自动移入弃用池
	TemporaryUntil          *time.Time                  `json:"temporaryUntil,omitempty"`          // 临时渠道到期时间
	DeprecatedAt            *time.Time                  `json:"deprecatedAt,omitempty"`            // 移入弃用池时间
}

// UpstreamModelRouting 模型映射、默认模型与 Responses 链开关。
type UpstreamModelRouting struct {
	FreeModelManualOrder bool                `json:"-"`                      // 由免费分组共享配置生成
	ModelMapping         map[string][]string `json:"modelMapping,omitempty"` // 模型重定向：源模型 -> 目标模型列表（支持多个备选）
	// ModelMappingChannels 是 ModelMapping 的并列覆盖：源模型 -> 目标模型 -> 目标渠道稳定 ID。
	ModelMappingChannels map[string]map[string]string `json:"modelMappingChannels,omitempty"`
	// ModelMappingOrder 是 ModelMapping 源键的匹配顺序，越靠前优先级越高。
	ModelMappingOrder        []string `json:"modelMappingOrder,omitempty"`
	DefaultModel             string   `json:"defaultModel,omitempty"`
	ResponsesModel           string   `json:"responsesModel,omitempty"`           // Images 转 Responses 时的主模型；图片模型仍由 modelMapping 决定
	EnablePreviousResponseID bool     `json:"enablePreviousResponseID,omitempty"` // Messages->Responses 是否启用 previous_response_id 链
}

// UpstreamImages 图片渠道参数。
type UpstreamImages struct {
	// ImagesExtraParams 是 Images 渠道的自定义上游参数。值按文本保存，配置校验时解析类型。
	ImagesExtraParams map[string]string `json:"imagesExtraParams,omitempty"`
	// ImagesForceNonStream 强制上游使用 stream: false。
	ImagesForceNonStream bool `json:"imagesForceNonStream,omitempty"`
	// ImagesOutputFormat 为空时跟随请求；显式选择时在两种图片协议中统一覆盖。
	ImagesOutputFormat string `json:"imagesOutputFormat,omitempty"`
	// GIF 帧参数为零时不覆盖，沿用请求或上游默认值。
	ImagesFrameCount      int `json:"imagesFrameCount,omitempty"`
	ImagesFrameDurationMS int `json:"imagesFrameDurationMs,omitempty"`
}

// UpstreamExtraParams 是 Messages / Responses / Gemini / Chat 渠道的通用自定义上游参数。
type UpstreamExtraParams struct {
	// ExtraParams 的键是最终上游请求体里的点号路径（如 seed、generationConfig.topK），
	// 值按文本保存，配置校验时解析类型；渠道值覆盖客户端同名字段。
	ExtraParams map[string]string `json:"extraParams,omitempty"`
}

// UpstreamEmbeddings Embeddings 渠道参数。
type UpstreamEmbeddings struct {
	// EmbeddingsDimensions 是 Embeddings 渠道固定的输出维度。大于零时覆盖请求体中的 dimensions。
	EmbeddingsDimensions int `json:"embeddingsDimensions,omitempty"`
}

// UpstreamVision 图片理解层配置。
type UpstreamVision struct {
	VisionCapable        bool   `json:"visionCapable"`                  // 渠道是否原生支持图片理解
	VisionLayerEnabled   bool   `json:"visionLayerEnabled,omitempty"`   // 是否为不支持图片的当前渠道指定优先图片理解渠道
	VisionLayerChannelID string `json:"visionLayerChannelId,omitempty"` // 优先调用的稳定渠道标识
	VisionLayerModel     string `json:"visionLayerModel,omitempty"`     // 可选：覆盖透传给图片理解渠道的模型名
}

// UpstreamReasoning 思考输出、缓存注入与 Gemini 兼容配置。
type UpstreamReasoning struct {
	GPTFastMode                 string `json:"gptFastMode,omitempty"`
	ClaudeFastMode              string `json:"claudeFastMode,omitempty"`
	PersistentMode              string `json:"persistentMode,omitempty"`
	InjectDummyThoughtSignature bool   `json:"injectDummyThoughtSignature,omitempty"` // 给空 thought_signature 注入 dummy 值
	StripThoughtSignature       bool   `json:"stripThoughtSignature,omitempty"`       // 移除 thought_signature 字段
	IncludeHistoryThinking      bool   `json:"includeHistoryThinking,omitempty"`      // 是否将历史 reasoning/thinking 回灌上游
	DisablePromptCacheInjection bool   `json:"disablePromptCacheInjection,omitempty"` // 是否禁用 Claude Prompt Cache 自动断点注入
	DisablePromptCacheKey       bool   `json:"disablePromptCacheKey,omitempty"`       // 是否禁用兼容上游的 prompt_cache_key
	RequireReasoningContent     bool   `json:"requireReasoningContent,omitempty"`     // 严格渠道要求 assistant 历史携带可恢复的原始推理
	ReasoningOutputMode         string `json:"reasoningOutputMode,omitempty"`         // Messages→Chat：空值/preserve 保留思考，hide 显式隐藏
	ReasoningEffort             string `json:"reasoningEffort,omitempty"`             // inherit/auto/none/low/high/xhigh/max
	ParseEmbeddedReasoning      bool   `json:"parseEmbeddedReasoning,omitempty"`      // Messages→Chat：显式解析正文中的 <think> 标签
}

// UpstreamKeepalive 缓存保活配置。
type UpstreamKeepalive struct {
	CacheKeepalive       CacheKeepaliveConfig `json:"cacheKeepalive,omitempty"`
	CacheKeepalivePaused bool                 `json:"cacheKeepalivePaused,omitempty"`
}

// UpstreamUpdateIdentity 是 UpstreamIdentity 的部分更新镜像；nil 表示未传、不覆盖。
type UpstreamUpdateIdentity struct {
	Name               *string  `json:"name"`
	PoolID             *string  `json:"poolId"`
	ServiceType        *string  `json:"serviceType"`
	BaseURL            *string  `json:"baseUrl"`
	BaseURLs           []string `json:"baseUrls"`
	UseFullURL         *bool    `json:"useFullUrl"`
	APIKeys            []string `json:"apiKeys"`
	DisabledBaseURLs   []string `json:"disabledBaseUrls"`
	DisabledAPIKeys    []string `json:"disabledApiKeys"`
	Description        *string  `json:"description"`
	Website            *string  `json:"website"`
	InsecureSkipVerify *bool    `json:"insecureSkipVerify"`
	ProxyMode          *string  `json:"proxyMode"`
	ProxyURL           *string  `json:"proxyUrl"`
	ClientIdentityMode *string  `json:"clientIdentityMode"`
	StreamMode         *string  `json:"streamMode"`

	APIKeyNames map[string]string `json:"apiKeyNames"`
}

// UpstreamUpdateScheduling 是 UpstreamScheduling 的部分更新镜像。
type UpstreamUpdateScheduling struct {
	MaxBranchConcurrency    *int       `json:"maxBranchConcurrency,omitempty"`
	MaxConcurrency          *int       `json:"maxConcurrency"`
	Priority                *int       `json:"priority"`
	Status                  *string    `json:"status"`
	PromotionUntil          *time.Time `json:"promotionUntil"`
	PromotionCount          *int       `json:"promotionCount"`
	LowQuality              *bool      `json:"lowQuality"`
	ExcludeFromConversation *bool      `json:"excludeFromConversation"`
	Temporary               *bool      `json:"temporary"`
	TemporaryUntil          *time.Time `json:"temporaryUntil"`
	DeprecatedAt            *time.Time `json:"deprecatedAt"`
}

// UpstreamUpdateModelRouting 是 UpstreamModelRouting 的部分更新镜像。
type UpstreamUpdateModelRouting struct {
	ModelMapping             map[string][]string          `json:"modelMapping"`
	ModelMappingChannels     map[string]map[string]string `json:"modelMappingChannels"`
	ModelMappingOrder        []string                     `json:"modelMappingOrder"`
	DefaultModel             *string                      `json:"defaultModel"`
	ResponsesModel           *string                      `json:"responsesModel"`
	EnablePreviousResponseID *bool                        `json:"enablePreviousResponseID"`
}

// UpstreamUpdateImages 是 UpstreamImages 的部分更新镜像。
type UpstreamUpdateImages struct {
	ImagesExtraParams     map[string]string `json:"imagesExtraParams"`
	ImagesForceNonStream  *bool             `json:"imagesForceNonStream"`
	ImagesOutputFormat    *string           `json:"imagesOutputFormat"`
	ImagesFrameCount      *int              `json:"imagesFrameCount"`
	ImagesFrameDurationMS *int              `json:"imagesFrameDurationMs"`
}

// UpstreamUpdateExtraParams 是 UpstreamExtraParams 的部分更新镜像；nil 表示未传，空 map 表示清空。
type UpstreamUpdateExtraParams struct {
	ExtraParams map[string]string `json:"extraParams"`
}

// UpstreamUpdateEmbeddings 是 UpstreamEmbeddings 的部分更新镜像。
type UpstreamUpdateEmbeddings struct {
	EmbeddingsDimensions *int `json:"embeddingsDimensions"`
}

// UpstreamUpdateVision 是 UpstreamVision 的部分更新镜像。
type UpstreamUpdateVision struct {
	VisionCapable        *bool   `json:"visionCapable"`
	VisionLayerEnabled   *bool   `json:"visionLayerEnabled"`
	VisionLayerChannelID *string `json:"visionLayerChannelId"`
	VisionLayerModel     *string `json:"visionLayerModel"`
}

// UpstreamUpdateReasoning 是 UpstreamReasoning 的部分更新镜像。
type UpstreamUpdateReasoning struct {
	GPTFastMode                 *string `json:"gptFastMode"`
	ClaudeFastMode              *string `json:"claudeFastMode"`
	PersistentMode              *string `json:"persistentMode"`
	InjectDummyThoughtSignature *bool   `json:"injectDummyThoughtSignature"`
	StripThoughtSignature       *bool   `json:"stripThoughtSignature"`
	IncludeHistoryThinking      *bool   `json:"includeHistoryThinking"`
	DisablePromptCacheInjection *bool   `json:"disablePromptCacheInjection"`
	DisablePromptCacheKey       *bool   `json:"disablePromptCacheKey"`
	RequireReasoningContent     *bool   `json:"requireReasoningContent"`
	ReasoningOutputMode         *string `json:"reasoningOutputMode"`
	ReasoningEffort             *string `json:"reasoningEffort"`
	ParseEmbeddedReasoning      *bool   `json:"parseEmbeddedReasoning"`
}

// UpstreamUpdateKeepalive 是 UpstreamKeepalive 的部分更新镜像。
type UpstreamUpdateKeepalive struct {
	CacheKeepalive       *CacheKeepaliveConfig `json:"cacheKeepalive"`
	CacheKeepalivePaused *bool                 `json:"cacheKeepalivePaused"`
}
