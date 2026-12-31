package config

import (
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fsnotify/fsnotify"

	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
)

// 核心类型定义

// UpstreamConfig 上游配置。字段按域内嵌在本文件，保持平铺字段访问与对外 JSON 键完全不变。
type UpstreamConfig struct {
	UpstreamKeepalive
	UpstreamIdentity
	UpstreamScheduling
	UpstreamModelRouting
	UpstreamImages
	UpstreamExtraParams
	UpstreamEmbeddings
	UpstreamVision
	UpstreamReasoning

	// upstreamProtocol 是发布快照时计算的实际上游协议；Images 的 openai 与 Chat 区分。
	upstreamProtocol string
	// channelKind 是渠道所属入口协议（messages / responses / chat / gemini 等），发布快照时写入。
	channelKind string
	// inheritedClientIdentity 是发布快照时从全局配置解析出的“继承身份”。
	inheritedClientIdentity string
	// 对话与图片的参数语法不同，校验时生成只读视图，消费前核对原值。
	parsedExtraParams  conversion.PreparedParams
	parsedImagesParams conversion.PreparedParams
}

// 文件和管理接口共用并发字段的解码规则：缺失保留默认值，显式 null 不合法。
type plainUpstream UpstreamConfig

type upstreamInput struct {
	plainUpstream
	Concurrency       *int `json:"maxConcurrency"`
	BranchConcurrency *int `json:"maxBranchConcurrency"`
}

func newUpstreamInput() upstreamInput {
	return upstreamInput{Concurrency: new(upstreamcontrol.DefaultConcurrency), BranchConcurrency: new(DefaultBranchConcurrency)}
}

func (input *upstreamInput) apply(dst *UpstreamConfig) error {
	if input.BranchConcurrency == nil || input.Concurrency == nil {
		return fmt.Errorf("maxConcurrency 和 maxBranchConcurrency 不能为 null")
	}
	if err := validateBranchConcurrency(*input.BranchConcurrency); err != nil {
		return err
	}
	if input.Status != ChannelStatusDeleted {
		if err := validateMaxConcurrency(*input.Concurrency); err != nil {
			return err
		}
	}
	channel := (*UpstreamConfig)(&input.plainUpstream)
	channel.MaxConcurrency = *input.Concurrency
	channel.MaxBranchConcurrency = *input.BranchConcurrency
	if err := ValidateReasoningOptions(channel); err != nil {
		return err
	}
	*dst = *channel
	return nil
}

// UnmarshalJSON 只接受当前格式；旧映射由配置文件的版本迁移处理。
func (u *UpstreamConfig) UnmarshalJSON(data []byte) error {
	input := newUpstreamInput()
	if err := decodeStrictConfigJSON(data, &input); err != nil {
		return err
	}
	return input.apply(u)
}

// ValidateReasoningOptions 拒绝未知思考输出模式；空值明确等价于 preserve。
func ValidateReasoningOptions(upstream *UpstreamConfig) error {
	if err := conversion.ValidateConversionReasoning(upstream); err != nil {
		return &ConfigError{Message: err.Error()}
	}
	return nil
}

// UpstreamUpdate 用于部分更新 UpstreamConfig；nil 指针表示本次更新未传、不覆盖。
// 身份字段保留独立补丁类型供外部构造，其余可选字段直接列出，避免维护多份镜像结构。
type UpstreamUpdate struct {
	ExpectedChannelID *string `json:"expectedChannelId,omitempty"`

	UpstreamUpdateIdentity

	CacheKeepalive       *CacheKeepaliveConfig `json:"cacheKeepalive"`
	CacheKeepalivePaused *bool                 `json:"cacheKeepalivePaused"`

	MaxBranchConcurrency    *int       `json:"maxBranchConcurrency,omitempty"`
	MaxConcurrency          *int       `json:"maxConcurrency"`
	Priority                *int       `json:"priority"`
	Status                  *string    `json:"status"`
	PromotionUntil          *time.Time `json:"promotionUntil"`
	PromotionCount          *int       `json:"promotionCount"`
	LowQuality              *bool      `json:"lowQuality"`
	Ignore429               *bool      `json:"ignore429"`
	ExcludeFromConversation *bool      `json:"excludeFromConversation"`
	Temporary               *bool      `json:"temporary"`
	TemporaryUntil          *time.Time `json:"temporaryUntil"`
	DeprecatedAt            *time.Time `json:"deprecatedAt"`

	ModelMapping             map[string][]string          `json:"modelMapping"`
	ModelMappingChannels     map[string]map[string]string `json:"modelMappingChannels"`
	ModelMappingOrder        []string                     `json:"modelMappingOrder"`
	DefaultModel             *string                      `json:"defaultModel"`
	ResponsesModel           *string                      `json:"responsesModel"`
	EnablePreviousResponseID *bool                        `json:"enablePreviousResponseID"`

	ImagesExtraParams     map[string]string `json:"imagesExtraParams"`
	ImagesForceNonStream  *bool             `json:"imagesForceNonStream"`
	ImagesOutputFormat    *string           `json:"imagesOutputFormat"`
	ImagesFrameCount      *int              `json:"imagesFrameCount"`
	ImagesFrameDurationMS *int              `json:"imagesFrameDurationMs"`

	// ExtraParams 为 nil 表示未传，空 map 表示清空。
	ExtraParams map[string]string `json:"extraParams"`

	EmbeddingsDimensions *int `json:"embeddingsDimensions"`

	VisionCapable        *bool   `json:"visionCapable"`
	VisionLayerEnabled   *bool   `json:"visionLayerEnabled"`
	VisionLayerChannelID *string `json:"visionLayerChannelId"`
	VisionLayerModel     *string `json:"visionLayerModel"`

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

func (u *UpstreamUpdate) UnmarshalJSON(data []byte) error {
	// 外层指针只在显式 null 时被清空；缺失字段的内层指针仍为 nil，不覆盖原值。
	type patch UpstreamUpdate
	var input struct {
		patch
		Concurrency       **int `json:"maxConcurrency"`
		BranchConcurrency **int `json:"maxBranchConcurrency"`
	}
	input.Concurrency = &input.MaxConcurrency
	input.BranchConcurrency = &input.MaxBranchConcurrency
	if err := decodeStrictConfigJSON(data, &input); err != nil {
		return err
	}
	if input.Concurrency == nil || input.BranchConcurrency == nil {
		return fmt.Errorf("maxConcurrency 和 maxBranchConcurrency 不能为 null")
	}
	if input.MaxConcurrency != nil {
		if err := validateMaxConcurrency(*input.MaxConcurrency); err != nil {
			return err
		}
	}
	if input.MaxBranchConcurrency != nil {
		if err := validateBranchConcurrency(*input.MaxBranchConcurrency); err != nil {
			return err
		}
	}
	*u = UpstreamUpdate(input.patch)
	return nil
}

// Config 配置结构
type Config struct {
	Search        *SearchSettings `json:"search,omitempty"`
	SchemaVersion int             `json:"schemaVersion"`
	// HistoricalKeysPending 表示配置已提交，完整历史 Key 快照尚待同步到指标库。
	// 同步成功即移除此标记及磁盘中的历史 Key，重启期间不能合并旧数据库覆盖它。
	HistoricalKeysPending bool `json:"historicalKeysPending,omitempty"`

	FreeChannels *FreeChannelsConfig `json:"freeChannels,omitempty"`
	Settings     SettingsConfig      `json:"settings"`

	Upstream     []UpstreamConfig `json:"upstream"`
	MessagePools []ChannelPool    `json:"messagePools,omitempty"`
	LoadBalance  string           `json:"loadBalance"` // 当前仅支持 failover

	// Responses 接口专用配置（独立于 /v1/messages）
	ResponsesUpstream    []UpstreamConfig `json:"responsesUpstream"`
	ResponsesPools       []ChannelPool    `json:"responsesPools,omitempty"`
	ResponsesLoadBalance string           `json:"responsesLoadBalance"`

	// Gemini 接口专用配置（独立于 /v1/messages 和 /v1/responses）
	GeminiUpstream    []UpstreamConfig `json:"geminiUpstream"`
	GeminiPools       []ChannelPool    `json:"geminiPools,omitempty"`
	GeminiLoadBalance string           `json:"geminiLoadBalance"`

	// Chat Completions 接口专用配置（独立于 Claude/Responses/Gemini）
	ChatUpstream    []UpstreamConfig `json:"chatUpstream"`
	ChatPools       []ChannelPool    `json:"chatPools,omitempty"`
	ChatLoadBalance string           `json:"chatLoadBalance"`

	// Images 接口专用配置（OpenAI Images API，独立渠道池）
	ImagesUpstream    []UpstreamConfig `json:"imagesUpstream"`
	ImagesPools       []ChannelPool    `json:"imagesPools,omitempty"`
	ImagesLoadBalance string           `json:"imagesLoadBalance"`

	// Embeddings 接口专用配置（OpenAI Embeddings API，独立渠道池）
	EmbeddingsUpstream    []UpstreamConfig `json:"embeddingsUpstream"`
	EmbeddingsPools       []ChannelPool    `json:"embeddingsPools,omitempty"`
	EmbeddingsLoadBalance string           `json:"embeddingsLoadBalance"`

	// Decisions 接口专用配置（Decisions API，独立渠道池）
	DecisionsUpstream    []UpstreamConfig `json:"decisionsUpstream"`
	DecisionsPools       []ChannelPool    `json:"decisionsPools,omitempty"`
	DecisionsLoadBalance string           `json:"decisionsLoadBalance"`

	// 旧全局值保留为未单独配置协议的初始状态，协议覆盖值互不影响。
	FuzzyModeEnabled    bool            `json:"fuzzyModeEnabled"`
	FuzzyModeByProtocol map[string]bool `json:"fuzzyModeByProtocol,omitempty"`

	// 渠道级与 Key 级熔断总开关。仅作为未单独配置协议时的默认值；
	// 关闭后该协议不再依据失败率跳过渠道或 Key，但仍照常记录失败统计。
	CircuitBreakerEnabled    bool            `json:"circuitBreakerEnabled"`
	CircuitBreakerByProtocol map[string]bool `json:"circuitBreakerByProtocol,omitempty"`

	// 客户端伪装：按入口协议选择要伪装的身份（messages / responses / chat / gemini）。
	// 取值 off、claude-code、codex、antigravity、opencode；渠道选择“继承全局”时读取对应协议的值。
	ClientDisguiseByProtocol map[string]string `json:"clientDisguiseByProtocol,omitempty"`

	// Insights 是对话复盘与群聊设置，两个功能开关默认关闭。
	// omitzero 让零值结构体不落盘，加载时再补默认值；显式写入的 0 仍交给校验器拒绝。
	Insights InsightsSettings `json:"insights,omitzero"`

	// OfficialSkills 是内置技能的业务设置，持久化在 .config/settings/official-skills.json。
	OfficialSkills OfficialSkillsSettings `json:"officialSkills,omitzero"`
}

// FailedKey 失败密钥记录
type FailedKey struct {
	Timestamp    time.Time
	FailureCount int
}

// ConfigManager 配置管理器
type ConfigManager struct {
	keepaliveEnabled      bool
	keepaliveRevision     uint64
	contentSafetyRevision uint64
	keepaliveSince        map[string]time.Time // 按渠道记录本次允许采集上下文的起点，不随快照持久化。
	keepaliveChanges      chan struct{}
	admission             *upstreamcontrol.Controller
	mu                    sync.RWMutex // 串行化配置写事务、重载与促销变更。
	published             atomic.Pointer[configSnapshot]
	failedMu              sync.RWMutex
	config                Config
	configFile            string
	watcher               *fsnotify.Watcher
	watcherMu             sync.Mutex
	disguiseChanges       chan struct{}
	failedKeysCache       map[string]*FailedKey
	keyRecoveryTime       time.Duration
	maxFailureCount       int
	stopChan              chan struct{} // 用于通知 goroutine 停止
	closeOnce             sync.Once     // 确保 Close 只执行一次
	closeErr              error
	workers               sync.WaitGroup

	// persistedDigest 是当前已持久化配置的内容摘要（R3）。
	// 用于 watcher 去重和保存前版本核对，不保存配置原文。
	persistedDigest      string
	splitPersistedDigest map[string]string
	reloadStatus         ConfigReloadStatus

	// historicalKeyStore 保存换 Key 后仍需聚合统计的旧 Key。
	// 未注入（指标持久化关闭）时，历史 Key 继续随配置保存。
	historicalKeyStore  HistoricalKeyStore
	historicalKeysReady bool

	// allowlistStore 将内容安全放行条目保存在 SQLite，避免落入 config.json 与导出/备份。
	// 未注入时（例如单元测试或未启用存储）保持随配置保存。
	allowlistStore       AllowlistStore
	allowlistReady       bool
	allowlistConfigDrift bool // 回滚失败保守停用内存放行开关后，标记内存开关与磁盘尚未对齐。
}

// 核心共享方法

// GetConfig 获取配置（返回深拷贝，确保并发安全）
func (cm *ConfigManager) GetConfig() Config {
	snapshot := cm.readSnapshot()
	return cloneConfig(snapshot.config)
}

// cloneConfig 隔离读取结果与写入候选；来源须为已发布快照或持锁的事务配置。
func cloneConfig(current Config) Config {
	cloned := current
	if current.Search != nil {
		search := current.Search.Clone()
		cloned.Search = &search
	}
	cloned.FuzzyModeByProtocol = maps.Clone(current.FuzzyModeByProtocol)
	cloned.CircuitBreakerByProtocol = maps.Clone(current.CircuitBreakerByProtocol)
	cloned.ClientDisguiseByProtocol = maps.Clone(current.ClientDisguiseByProtocol)
	if current.FreeChannels != nil {
		free := *current.FreeChannels
		free.Kilo.Models = slices.Clone(free.Kilo.Models)
		cloned.FreeChannels = &free
	}
	for _, set := range cloned.channelSets() {
		*set.upstreams = cloneUpstreamList(*set.upstreams)
		*set.pools = slices.Clone(*set.pools)
	}
	cloned.Settings = cloneSettingsConfig(current.Settings)
	cloned.OfficialSkills = cloneOfficialSkillsSettings(current.OfficialSkills)
	return cloned
}

// 本文件按域拆分 UpstreamConfig 的平铺字段。所有子结构都以匿名内嵌方式
// 进入 UpstreamConfig：字段访问与对外 JSON 键保持不变，仅用于让类型定义按职责分组。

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
	Ignore429               bool                        `json:"ignore429,omitempty"`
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
