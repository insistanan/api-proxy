package config

import (
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/protocol/codec"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/orchestration/upstreamcontrol"

	"github.com/fsnotify/fsnotify"
)

// ============== 核心类型定义 ==============

// UpstreamConfig 上游配置
type UpstreamConfig struct {
	CacheKeepalive       CacheKeepaliveConfig `json:"cacheKeepalive,omitempty"`
	CacheKeepalivePaused bool                 `json:"cacheKeepalivePaused,omitempty"`
	BuiltinProvider      string               `json:"builtinProvider,omitempty"`
	MaxBranchConcurrency int                  `json:"maxBranchConcurrency"` // 渠道同时处理的独立分支上限，默认 3
	// MaxConcurrency 保存用户设置的并发上限。生效上限和实际上游协议
	// 在发布配置时计算，不写入配置文件。
	MaxConcurrency       int                         `json:"maxConcurrency"`               // URL、协议、Key 相同的配置共享最小上限
	EffectiveConcurrency []EffectiveConcurrencyLimit `json:"-"`                            // 仅管理接口输出
	// ClientIdentityMode 渠道显式身份；inherit 表示读取所属入口协议的全局身份。
	ClientIdentityMode string `json:"clientIdentityMode,omitempty"`
	// upstreamProtocol 是发布快照时计算的实际上游协议；Images 的 openai 与 Chat 区分。
	upstreamProtocol string
	// retiredOptions 是普通保存时保留、但不参与调度或导出的旧字段。
	retiredOptions string
	// channelKind 是渠道所属入口协议（messages / responses / chat / gemini 等），发布快照时写入。
	channelKind string
	// inheritedClientIdentity 是发布快照时从全局配置解析出的“继承身份”。
	inheritedClientIdentity string
	// clientIdentitySupported 表示该入口协议是否允许客户端伪装。
	clientIdentitySupported bool
	// noClientIdentity 为旧测试保留的协议 gate；生产快照使用 clientIdentitySupported。
	noClientIdentity bool

	ID                 string              `json:"id,omitempty"`     // 稳定渠道标识，避免数组位置变化影响关联状态
	PoolID             string              `json:"poolId,omitempty"` // 所属渠道分组；空值迁移到兜底分组
	BaseURL            string              `json:"baseUrl"`
	BaseURLs           []string            `json:"baseUrls,omitempty"`   // 多 BaseURL 支持（failover 模式）
	UseFullURL         bool                `json:"useFullUrl,omitempty"` // 使用完整请求地址，不自动追加版本号和接口路径
	APIKeys            []string            `json:"apiKeys"`
	HistoricalAPIKeys  []string            `json:"historicalApiKeys,omitempty"` // 历史 API Key（用于统计聚合，换 Key 后保留旧 Key 的统计数据）
	ServiceType        string              `json:"serviceType"`                 // gemini、openai、claude、responses，按入口校验可用类型
	Name               string              `json:"name,omitempty"`
	Description        string              `json:"description,omitempty"`
	Website            string              `json:"website,omitempty"`
	InsecureSkipVerify bool                `json:"insecureSkipVerify,omitempty"`
	ProxyMode          string              `json:"proxyMode,omitempty"` // inherit（继承全局）、direct（直连）、custom（独立代理）
	ProxyURL           string              `json:"proxyUrl,omitempty"`
	ModelMapping       map[string][]string `json:"modelMapping,omitempty"` // 模型重定向：源模型 -> 目标模型列表（支持多个备选）
	// ModelMappingChannels 是 ModelMapping 的并列覆盖：源模型 -> 目标模型 -> 目标渠道稳定 ID。
	// 命中的目标若在此登记了渠道，则改由该渠道（同协议、单跳）执行；未登记则沿用本渠道。
	// 与 ModelMapping 分开存放，避免改动一对多映射的形状。
	ModelMappingChannels map[string]map[string]string `json:"modelMappingChannels,omitempty"`
	// ModelMappingOrder 是 ModelMapping 源键的匹配顺序，越靠前优先级越高；
	// 由渠道编辑页拖拽排序维护。为空表示遗留配置，按旧语义匹配（* 优先，
	// 其次精确，再按源名长度模糊匹配）。
	ModelMappingOrder []string `json:"modelMappingOrder,omitempty"`
	DefaultModel      string   `json:"defaultModel,omitempty"`
	ResponsesModel    string   `json:"responsesModel,omitempty"` // Images 转 Responses 时的主模型；图片模型仍由 modelMapping 决定
	// ImagesExtraParams 是 Images 渠道的自定义上游参数。值按文本保存，发送前再解析类型。
	// 只注入原生 Images 的 JSON 或 multipart；Responses 渠道只保存，不注入。
	ImagesExtraParams map[string]string `json:"imagesExtraParams,omitempty"`
	// ImagesForceNonStream 强制上游使用 stream: false。
	// 客户端要 JSON 时原样返回完整结果；要 SSE 时把完整结果包成一条 completed 事件。
	ImagesForceNonStream bool `json:"imagesForceNonStream,omitempty"`
	// ImagesOutputFormat 为空时跟随请求；显式选择时在两种图片协议中统一覆盖。
	ImagesOutputFormat string `json:"imagesOutputFormat,omitempty"`
	// GIF 帧参数为零时不覆盖，沿用请求或上游默认值。
	ImagesFrameCount      int `json:"imagesFrameCount,omitempty"`
	ImagesFrameDurationMS int `json:"imagesFrameDurationMs,omitempty"`
	// EmbeddingsDimensions 是 Embeddings 渠道固定的输出维度。大于零时覆盖请求体中的 dimensions，
	// 用于上游模型只接受固定维度的情况；零表示不覆盖，请求体原样透传。
	EmbeddingsDimensions int `json:"embeddingsDimensions,omitempty"`
	// 多渠道调度相关字段
	Priority                int        `json:"priority"`                          // 渠道优先级（数字越小优先级越高，默认按索引）
	Status                  string     `json:"status"`                            // active、suspended、disabled、deprecated、deleted
	PromotionUntil          *time.Time `json:"promotionUntil,omitempty"`          // 促销截止时间；分组内健康渠道临时优先，仍受对话路由与熔断约束
	PromotionCount          int        `json:"promotionCount,omitempty"`          // 促销期剩余请求次数，每次成功请求递减，到0自动清除
	LowQuality              bool       `json:"lowQuality,omitempty"`              // 低质量渠道标记：启用后强制本地估算 token，偏差>5%时使用本地值
	VisionCapable           bool       `json:"visionCapable"`                     // 渠道是否原生支持图片理解，可直接接收图片，也可被图片理解层调用
	ExcludeFromConversation bool       `json:"excludeFromConversation,omitempty"` // 不参与常规对话调度
	VisionLayerEnabled      bool       `json:"visionLayerEnabled,omitempty"`      // 是否为不支持图片的当前渠道指定优先图片理解渠道
	VisionLayerChannelID    string     `json:"visionLayerChannelId,omitempty"`    // 优先调用的稳定渠道标识；未启用时自动使用公共图片理解池
	VisionLayerModel        string     `json:"visionLayerModel,omitempty"`        // 可选：覆盖透传给图片理解渠道的模型名
	Temporary               bool       `json:"temporary,omitempty"`               // 临时渠道：到期后自动移入弃用池
	TemporaryUntil          *time.Time `json:"temporaryUntil,omitempty"`          // 临时渠道到期时间
	DeprecatedAt            *time.Time `json:"deprecatedAt,omitempty"`            // 移入弃用池时间
	// Gemini 特定配置
	InjectDummyThoughtSignature bool   `json:"injectDummyThoughtSignature,omitempty"` // 给空 thought_signature 注入 dummy 值（兼容 x666.me 等要求必须有该字段的 API）
	StripThoughtSignature       bool   `json:"stripThoughtSignature,omitempty"`       // 移除 thought_signature 字段（兼容旧版 Gemini API）
	IncludeHistoryThinking      bool   `json:"includeHistoryThinking,omitempty"`      // 是否将历史 reasoning/thinking 回灌上游
	DisablePromptCacheInjection bool   `json:"disablePromptCacheInjection,omitempty"` // 是否禁用 Claude Prompt Cache 自动断点注入
	DisablePromptCacheKey       bool   `json:"disablePromptCacheKey,omitempty"`       // 是否禁用兼容上游的 prompt_cache_key
	RequireReasoningContent     bool   `json:"requireReasoningContent,omitempty"`     // 严格渠道要求 assistant 历史携带可恢复的原始推理
	ReasoningOutputMode         string `json:"reasoningOutputMode,omitempty"`         // Messages→Chat：空值/preserve 保留思考，hide 显式隐藏
	ReasoningEffort             string `json:"reasoningEffort,omitempty"`             // inherit 跟随请求；auto 移除控制；none/low/high/xhigh/max 强制覆盖上游思考参数
	ParseEmbeddedReasoning      bool   `json:"parseEmbeddedReasoning,omitempty"`      // Messages→Chat：显式解析正文中的 <think>/<thinking> 标签
	EnablePreviousResponseID    bool   `json:"enablePreviousResponseID,omitempty"`    // Messages->Responses 是否启用 previous_response_id 链
}

// UnmarshalJSON 只接受当前格式；旧映射由配置文件的版本迁移处理。
func (u *UpstreamConfig) UnmarshalJSON(data []byte) error {
	type upstreamConfigAlias UpstreamConfig
	alias := upstreamConfigAlias{MaxConcurrency: upstreamcontrol.DefaultConcurrency, MaxBranchConcurrency: DefaultBranchConcurrency}
	fields := struct {
		*upstreamConfigAlias
		Retired json.RawMessage `json:"compaction"`
	}{upstreamConfigAlias: &alias}
	if err := decodeStrictConfigJSON(data, &fields); err != nil {
		return err
	}
	if err := validateExplicitBranchConcurrency(data); err != nil {
		return err
	}
	if alias.Status != ChannelStatusDeleted {
		if err := validateMaxConcurrency(alias.MaxConcurrency); err != nil {
			return err
		}
	}
	*u = UpstreamConfig(alias)
	u.retiredOptions = string(fields.Retired)
	return ValidateReasoningOptions(u)
}

// ValidateReasoningOptions 拒绝未知思考输出模式；空值明确等价于 preserve。
func ValidateReasoningOptions(upstream *UpstreamConfig) error {
	if upstream == nil {
		return nil
	}
	switch upstream.ReasoningOutputMode {
	case "", "preserve", "hide":
	default:
		return &ConfigError{Message: "reasoningOutputMode 必须是 preserve 或 hide"}
	}
	switch upstream.ReasoningEffort {
	case "", "inherit", "auto", "none", "low", "high", "xhigh", "max":
		return nil
	default:
		return &ConfigError{Message: "reasoningEffort 必须是 inherit、auto、none、low、high、xhigh 或 max"}
	}
}

// UpstreamUpdate 用于部分更新 UpstreamConfig
type UpstreamUpdate struct {
	ExpectedChannelID    *string               `json:"expectedChannelId,omitempty"`
	MaxBranchConcurrency *int                  `json:"maxBranchConcurrency,omitempty"`
	CacheKeepalive       *CacheKeepaliveConfig `json:"cacheKeepalive"`
	CacheKeepalivePaused *bool                 `json:"cacheKeepalivePaused"`
	MaxConcurrency       *int                  `json:"maxConcurrency"`
	ClientIdentityMode   *string               `json:"clientIdentityMode"` // inherit、api、claude-code、codex、antigravity、opencode；compatibility 为遗留值
	Name                 *string               `json:"name"`
	PoolID               *string               `json:"poolId"`
	ServiceType          *string               `json:"serviceType"`
	BaseURL              *string               `json:"baseUrl"`
	BaseURLs             []string              `json:"baseUrls"`
	UseFullURL           *bool                 `json:"useFullUrl"`
	APIKeys              []string              `json:"apiKeys"`
	Description          *string               `json:"description"`
	Website              *string               `json:"website"`
	InsecureSkipVerify   *bool                 `json:"insecureSkipVerify"`
	ProxyMode            *string               `json:"proxyMode"`
	ProxyURL             *string               `json:"proxyUrl"`
	ModelMapping         map[string][]string   `json:"modelMapping"` // 支持一对多映射
	// ModelMappingChannels 与 ModelMapping 同步更新：传入即整体替换，并按新的 ModelMapping 修剪失效条目。
	ModelMappingChannels map[string]map[string]string `json:"modelMappingChannels"`
	// ModelMappingOrder 与 ModelMapping 同步更新：源键匹配顺序，越靠前优先级越高。
	ModelMappingOrder []string `json:"modelMappingOrder"`
	DefaultModel      *string  `json:"defaultModel"`
	ResponsesModel    *string  `json:"responsesModel"`
	// ImagesExtraParams 为 nil 表示本次更新未传、不覆盖；空 map 表示清空。
	ImagesExtraParams map[string]string `json:"imagesExtraParams"`
	// ImagesForceNonStream 为 nil 表示本次更新未传、不覆盖。
	ImagesForceNonStream *bool `json:"imagesForceNonStream"`
	// 输出设置未传时保留；空字符串和零分别用于清除格式与 GIF 帧覆盖。
	ImagesOutputFormat    *string `json:"imagesOutputFormat"`
	ImagesFrameCount      *int    `json:"imagesFrameCount"`
	ImagesFrameDurationMS *int    `json:"imagesFrameDurationMs"`
	// EmbeddingsDimensions 为 nil 表示本次更新未传、不覆盖；零表示清除覆盖。
	EmbeddingsDimensions *int `json:"embeddingsDimensions"`
	// 多渠道调度相关字段
	Priority                *int       `json:"priority"`
	Status                  *string    `json:"status"`
	PromotionUntil          *time.Time `json:"promotionUntil"`
	PromotionCount          *int       `json:"promotionCount"`
	LowQuality              *bool      `json:"lowQuality"`
	VisionCapable           *bool      `json:"visionCapable"`
	ExcludeFromConversation *bool      `json:"excludeFromConversation"`
	VisionLayerEnabled      *bool      `json:"visionLayerEnabled"`
	VisionLayerChannelID    *string    `json:"visionLayerChannelId"`
	VisionLayerModel        *string    `json:"visionLayerModel"`
	Temporary               *bool      `json:"temporary"`
	TemporaryUntil          *time.Time `json:"temporaryUntil"`
	DeprecatedAt            *time.Time `json:"deprecatedAt"`
	// Gemini 特定配置
	InjectDummyThoughtSignature *bool   `json:"injectDummyThoughtSignature"`
	StripThoughtSignature       *bool   `json:"stripThoughtSignature"`
	IncludeHistoryThinking      *bool   `json:"includeHistoryThinking"`
	DisablePromptCacheInjection *bool   `json:"disablePromptCacheInjection"`
	DisablePromptCacheKey       *bool   `json:"disablePromptCacheKey"`
	RequireReasoningContent     *bool   `json:"requireReasoningContent"`
	ReasoningOutputMode         *string `json:"reasoningOutputMode"`
	ReasoningEffort             *string `json:"reasoningEffort"`
	ParseEmbeddedReasoning      *bool   `json:"parseEmbeddedReasoning"`
	EnablePreviousResponseID    *bool   `json:"enablePreviousResponseID"`
}

func (u *UpstreamUpdate) UnmarshalJSON(data []byte) error {
	type upstreamUpdateAlias UpstreamUpdate
	var alias upstreamUpdateAlias
	if err := decodeStrictConfigJSON(data, &alias); err != nil {
		return err
	}
	if err := validateExplicitBranchConcurrency(data); err != nil {
		return err
	}
	*u = UpstreamUpdate(alias)
	return nil
}

// SettingsConfig 集中承载可由管理界面维护的全局设置，便于后续扩展其他设置分类。
type SettingsConfig struct {
	Network       NetworkSettings     `json:"network"`
	ContentSafety ContentSafetyConfig `json:"contentSafety"`
	// Disguise 客户端伪装版本与自动同步设置。
	Disguise DisguiseSettings `json:"disguise"`
	// Gateway 请求、日志和存储策略；路径和持久化开关在重启后生效。
	Gateway GatewaySettings `json:"gateway"`
	// Prompts 通用提示词版本库：集中维护一份可下发到各智能体客户端
	// （Claude Code / Codex / OpenCode / pi / DSH）全局提示词文件的提示词，
	// 带版本号与生效版本标记，由客户端配置页"一键配置提示词"消费。
	Prompts PromptSettings `json:"prompts"`
	// Extensions 保存项目 Skills 目录与 Git 同步设置。
	Extensions ExtensionsSettings `json:"extensions"`
}

// promptEntryLimits / promptContentMaxBytes 通用提示词的规模上限。
// 版本数与单条内容都做上限，防止配置文件被误提交超大内容拖垮热重载。
const (
	maxPromptEntries     = 50
	maxPromptVersionLen  = 64
	maxPromptNoteLen     = 200
	maxPromptContentByte = 1 << 20 // 1 MiB
)

// PromptSettings 通用提示词版本库。
// ActiveVersion 指向 Entries 中当前生效的版本；为空表示尚未指定生效版本
// （此时客户端配置页的一键写入默认选项退化为"第一个版本"并提示用户去设置）。
type PromptSettings struct {
	Entries       []PromptEntry `json:"entries"`
	ActiveVersion string        `json:"activeVersion"`
}

// PromptEntry 一个通用提示词版本。Version 由用户填写（如 v1、2026-09），
// 在版本库内唯一；UpdatedAt 为毫秒时间戳，由后端保存时刷新。
type PromptEntry struct {
	Version   string `json:"version"`
	Note      string `json:"note"`
	Content   string `json:"content"`
	UpdatedAt int64  `json:"updatedAt"`
}

// DisguiseSettings 客户端伪装版本设置。
type DisguiseSettings struct {
	// ClaudeCodeVersion 自定义 Claude Code 伪装版本号，为空表示跟随最新或内置默认值。
	ClaudeCodeVersion string `json:"claudeCodeVersion"`
	// CodexVersion 自定义 Codex CLI 伪装版本号，为空表示跟随最新或内置默认值。
	CodexVersion string `json:"codexVersion"`
	// AntigravityVersion 自定义 Antigravity 伪装版本号，为空表示使用内置默认值。
	// Antigravity 不在 npm 分发，没有自动同步来源，只能手动维护。
	AntigravityVersion string `json:"antigravityVersion"`
	// OpenCodeVersion 自定义 OpenCode 伪装版本号，为空表示使用内置默认值。
	OpenCodeVersion string `json:"opencodeVersion"`
	// AutoUpdateFromRegistry 是否定时从 npm registry 自动同步最新版本（默认 true）。
	// 仅对 Claude Code / Codex 生效，Antigravity / OpenCode 无公开版本源。
	AutoUpdateFromRegistry bool `json:"autoUpdateFromRegistry"`
	// IdentityPatterns 是自定义的 Agent 身份开场白正则（Go 语法）。
	// 与内置规则叠加生效，用于上游新增/修改指纹时免编译补充；保存时校验编译。
	IdentityPatterns []string `json:"identityPatterns,omitempty"`
}

// NetworkSettings 网络相关设置。
type NetworkSettings struct {
	UpstreamProxyURL     string `json:"upstreamProxyUrl"`
	UpstreamProxyEnabled bool   `json:"upstreamProxyEnabled"`
}

// ContentSafetyConfig 内容安全相关设置。
type ContentSafetyConfig struct {
	Enabled       bool                `json:"enabled"`
	SensitiveData SensitiveDataConfig `json:"sensitiveData"`
	SensitiveWord SensitiveWordConfig `json:"sensitiveWord"`
	SensitiveInfo SensitiveInfoConfig `json:"sensitiveInfo"`
	Credential    CredentialConfig    `json:"credential"`
	DangerousCmd  DangerousCmdConfig  `json:"dangerousCmd"`
	Whitelist     WhitelistConfig     `json:"whitelist"`
	// Allowlist 字符串级放行字面量：条目与命中片段完全相等时跳过全部检测维度
	// （整段相等则跳过该 segment；子串相等则丢弃该命中）。与 Whitelist（按工具名
	// 放行 tool_result/tool_argument）语义不同，勿混用。
	Allowlist   AllowlistConfig   `json:"allowlist"`
	CustomRules CustomRulesConfig `json:"customRules"`
}

// AllowlistConfig 字符串级放行字面量设置。
type AllowlistConfig struct {
	Enabled bool     `json:"enabled"`
	Entries []string `json:"entries"`
}

// CustomRulesConfig 自定义检测规则。命中走可逆脱敏（占位符 + 回答还原），
// 仅在 sensitiveData.mode=mask 时参与；block 模式下无意义（没有拦截语义）。
type CustomRulesConfig struct {
	Enabled bool             `json:"enabled"`
	Rules   []CustomRuleItem `json:"rules"`
}

// CustomRuleItem 是一条用户自定义的正则检测规则。
type CustomRuleItem struct {
	Name    string `json:"name"`
	Type    string `json:"type"`    // 占位符类型前缀，[A-Z0-9_]{1,16}，如 CUSTOM / CODENAME
	Pattern string `json:"pattern"` // Go RE2 正则（结构免疫灾难性回溯）
}

// SensitiveDataConfig 统一控制敏感信息与凭据命中后的处置方式。
// 各检测分组仍负责决定检测哪些内置规则。
type SensitiveDataConfig struct {
	Mode string `json:"mode"`
}

// SensitiveWordConfig 敏感词检测设置。
// CustomWords 仅预留给配置文件和后续管理能力，本轮不提供独立 CRUD 界面。
type SensitiveWordConfig struct {
	Enabled               bool     `json:"enabled"`
	PornographyEnabled    bool     `json:"pornographyEnabled"`
	GamblingEnabled       bool     `json:"gamblingEnabled"`
	DrugsEnabled          bool     `json:"drugsEnabled"`
	ViolenceTerrorEnabled bool     `json:"violenceTerrorEnabled"`
	PoliticalEnabled      bool     `json:"politicalEnabled"`
	IllegalCrimeEnabled   bool     `json:"illegalCrimeEnabled"`
	CustomWords           []string `json:"customWords"`
}

// SensitiveInfoConfig 请求方向的个人信息检测设置。
type SensitiveInfoConfig struct {
	Enabled      bool     `json:"enabled"`
	Mode         string   `json:"mode"`
	EnabledRules []string `json:"enabledRules"`
	// IPMaskScope 决定 IP 地址规则的生效范围：
	//   - "public"：仅掩码公网单播地址（默认）
	//   - "all"：所有合法形态的地址都掩码（包含私网/保留/文档段）
	// 空字符串等价于 "public"。
	IPMaskScope string `json:"ipMaskScope,omitempty"`
}

// CredentialConfig 凭据检测设置。
// 注意：UserInputMode / ToolResultMode / ToolArgumentMode 是历史遗留的按来源细分
// 处置模式，运行时已不再读取——凭据处置统一由 SensitiveData.Mode 决定（与个人信息
// 同一个切换器）。字段保留仅为兼容旧配置文件的加载与校验，勿在新代码中消费。
type CredentialConfig struct {
	Enabled          bool     `json:"enabled"`
	UserInputMode    string   `json:"userInputMode"`
	ToolResultMode   string   `json:"toolResultMode"`
	ToolArgumentMode string   `json:"toolArgumentMode"`
	EnabledRules     []string `json:"enabledRules"`
}

// DangerousCmdConfig 响应方向的危险命令检测设置。
type DangerousCmdConfig struct {
	Enabled      bool                     `json:"enabled"`
	EnabledRules []string                 `json:"enabledRules"`
	AIGate       DangerousCmdAIGateConfig `json:"aiGate"`
}

// DangerousCmdAIGateConfig 危险命令 AI 闸门设置。启用后命中危险命令不再直接拦截，
// 而是先查会话级白/黑名单，再由代理调用一个大模型渠道二次判断；
// AI 判定危险时挂起请求等待用户白名单（WaitSeconds 秒，超时拦截），
// AI 判定安全时立即放行并保留同长度的否决窗口。AI 判断失败一律拦截。
type DangerousCmdAIGateConfig struct {
	Enabled bool `json:"enabled"`
	// ChannelID 指定判断渠道的稳定 ID；为空时在所选协议的渠道池内自动选择。
	ChannelID string `json:"channelId"`
	// Protocol 为空或 chat 时使用对话渠道；decisions 使用 Decisions 池及原生格式，systemone 仅兼容旧配置。
	Protocol string `json:"protocol,omitempty"`
	// Model 为空时沿用渠道默认模型；非空时按渠道映射解析，覆盖渠道默认模型。
	Model string `json:"model,omitempty"`
	// WaitSeconds 用户决定窗口秒数，范围 3-120，默认 10。
	WaitSeconds int `json:"waitSeconds"`
}

// DefaultAIGateWaitSeconds 是用户决定窗口的默认值。
const DefaultAIGateWaitSeconds = 10

// WhitelistConfig 内容安全白名单设置。命中白名单的片段跳过拦截但记录审计事件，
// 让拦截记录页能看见"已放行"的条目。当前只支持按工具名放行：tool_result 与
// tool_argument 来源的片段若关联到白名单中的工具名，则跳过全部检测维度。
type WhitelistConfig struct {
	Enabled   bool     `json:"enabled"`
	ToolNames []string `json:"toolNames"`
}

const (
	SensitiveInfoRulePhone     = "phone"
	SensitiveInfoRuleIDCard    = "id_card"
	SensitiveInfoRuleEmail     = "email"
	SensitiveInfoRuleIPAddress = "ip_address"
	SensitiveInfoRuleBankCard  = "bank_card"

	// SensitiveInfoIPMaskScopePublic 仅掩码公网单播地址。
	SensitiveInfoIPMaskScopePublic = "public"
	// SensitiveInfoIPMaskScopeAll 掩码全部合法形态的地址，含私网/保留/文档段。
	SensitiveInfoIPMaskScopeAll = "all"

	ContentSafetyModeAudit = "audit"
	ContentSafetyModeBlock = "block"
	ContentSafetyModeMask  = "mask"

	CredentialRuleAPIKey           = "api_key"
	CredentialRuleNamedSecret      = "named_secret"
	CredentialRulePrivateKey       = "private_key"
	CredentialRuleConnectionString = "connection_string"
	CredentialRuleHighEntropy      = "high_entropy"

	DangerousCmdRuleDestructive          = "destructive"
	DangerousCmdRuleDownloadExecute      = "download_execute"
	DangerousCmdRuleReverseShell         = "reverse_shell"
	DangerousCmdRulePrivilegeEscalation  = "privilege_escalation"
	DangerousCmdRuleEnvironmentTampering = "environment_tampering"
)

// DefaultContentSafetyConfig 返回开箱即用的内容安全默认设置。
func DefaultContentSafetyConfig() ContentSafetyConfig {
	return ContentSafetyConfig{
		Enabled: false,
		SensitiveData: SensitiveDataConfig{
			Mode: ContentSafetyModeBlock,
		},
		SensitiveWord: SensitiveWordConfig{
			Enabled:               false,
			PornographyEnabled:    false,
			GamblingEnabled:       false,
			DrugsEnabled:          false,
			ViolenceTerrorEnabled: false,
			PoliticalEnabled:      false,
			IllegalCrimeEnabled:   false,
			CustomWords:           []string{},
		},
		SensitiveInfo: SensitiveInfoConfig{
			Enabled:      false,
			Mode:         ContentSafetyModeMask,
			EnabledRules: []string{},
			IPMaskScope:  SensitiveInfoIPMaskScopeAll,
		},
		Credential: CredentialConfig{
			Enabled:          false,
			UserInputMode:    ContentSafetyModeBlock,
			ToolResultMode:   ContentSafetyModeBlock,
			ToolArgumentMode: ContentSafetyModeBlock,
			EnabledRules:     []string{},
		},
		Whitelist: WhitelistConfig{
			Enabled:   false,
			ToolNames: []string{},
		},
		DangerousCmd: DangerousCmdConfig{
			Enabled:      false,
			EnabledRules: []string{},
			AIGate: DangerousCmdAIGateConfig{
				Enabled:     false,
				ChannelID:   "",
				WaitSeconds: DefaultAIGateWaitSeconds,
			},
		},
		Allowlist: AllowlistConfig{
			Enabled: true,
			Entries: []string{"127.0.0.1", "localhost", "0.0.0.0", "::1"},
		},
		CustomRules: CustomRulesConfig{
			Enabled: false,
			Rules:   []CustomRuleItem{},
		},
	}
}

// Config 配置结构
type Config struct {
	SchemaVersion int `json:"schemaVersion"`
	// HistoricalKeysPending 表示配置已提交，完整历史 Key 快照尚待同步到指标库。
	// 同步成功即移除此标记及磁盘中的历史 Key，重启期间不能合并旧数据库覆盖它。
	HistoricalKeysPending bool `json:"historicalKeysPending,omitempty"`

	FreeChannels *FreeChannelsConfig `json:"freeChannels,omitempty"`
	Settings     SettingsConfig      `json:"settings"`

	Upstream        []UpstreamConfig `json:"upstream"`
	MessagePools    []ChannelPool    `json:"messagePools,omitempty"`
	CurrentUpstream int              `json:"currentUpstream,omitempty"` // 已废弃：旧格式兼容用
	LoadBalance     string           `json:"loadBalance"`               // 当前仅支持 failover

	// Responses 接口专用配置（独立于 /v1/messages）
	ResponsesUpstream        []UpstreamConfig `json:"responsesUpstream"`
	ResponsesPools           []ChannelPool    `json:"responsesPools,omitempty"`
	CurrentResponsesUpstream int              `json:"currentResponsesUpstream,omitempty"` // 已废弃：旧格式兼容用
	ResponsesLoadBalance     string           `json:"responsesLoadBalance"`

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

	// 客户端伪装：按入口协议选择要伪装的身份（messages / responses / chat / gemini）。
	// 取值 off、claude-code、codex、antigravity、opencode；渠道选择“继承全局”时读取对应协议的值。
	ClientDisguiseByProtocol map[string]string `json:"clientDisguiseByProtocol,omitempty"`
	// 以下两个布尔值是旧版配置的兼容字段，读取时迁移到 ClientDisguiseByProtocol。
	ClaudeCodeDisguiseEnabled bool `json:"claudeCodeDisguiseEnabled,omitempty"`
	CodexDisguiseEnabled      bool `json:"codexDisguiseEnabled,omitempty"`
}

// FailedKey 失败密钥记录
type FailedKey struct {
	Timestamp    time.Time
	FailureCount int
}

// ConfigManager 配置管理器
type ConfigManager struct {
	keepaliveEnabled  bool
	keepaliveRevision uint64
	keepaliveSince    map[string]time.Time // 按渠道记录本次允许采集上下文的起点，不随快照持久化。
	keepaliveChanges  chan struct{}
	admission         *upstreamcontrol.Controller
	mu                sync.RWMutex
	config            Config
	configFile        string
	watcher           *fsnotify.Watcher
	disguiseChanges   chan struct{}
	failedKeysCache   map[string]*FailedKey
	keyRecoveryTime   time.Duration
	maxFailureCount   int
	stopChan          chan struct{} // 用于通知 goroutine 停止
	closeOnce         sync.Once     // 确保 Close 只执行一次
	closeErr          error
	workers           sync.WaitGroup

	// persistedDigest 是当前已持久化配置的内容摘要（R3）。
	// 用于 watcher 去重和保存前版本核对，不保存配置原文。
	persistedDigest string
	reloadStatus    ConfigReloadStatus

	// historicalKeyStore 保存换 Key 后仍需聚合统计的旧 Key。
	// 未注入（指标持久化关闭）时，历史 Key 继续随配置保存。
	historicalKeyStore  HistoricalKeyStore
	historicalKeysReady bool
}

// ============== 核心共享方法 ==============

// GetConfig 获取配置（返回深拷贝，确保并发安全）
func (cm *ConfigManager) GetConfig() Config {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cloneConfig(cm.config)
}

// cloneConfig 隔离读取快照与写入候选；调用方持锁读取当前配置后再复制。
func cloneConfig(current Config) Config {
	cloned := current
	cloned.FuzzyModeByProtocol = maps.Clone(current.FuzzyModeByProtocol)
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
	return cloned
}

// GetNextAPIKey 获取下一个 API 密钥（纯 failover 模式）
// apiType: 接口类型（Messages/Responses/Gemini），用于日志标签前缀
func (cm *ConfigManager) GetNextAPIKey(upstream *UpstreamConfig, failedKeys map[string]bool, apiType string) (string, error) {
	if len(upstream.APIKeys) == 0 {
		return "", fmt.Errorf("上游 %s 没有可用的API密钥", upstream.Name)
	}
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	now := time.Now()
	oldestTime := now
	oldestKey := ""
	hasOldest := false
	for index, key := range upstream.APIKeys {
		if failedKeys[key] {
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
	cm.mu.Lock()
	defer cm.mu.Unlock()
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

// failureRecoveryTime 在持有配置锁时读取失败次数对应的冷却窗口。
func (cm *ConfigManager) failureRecoveryTime(failure *FailedKey) time.Duration {
	if failure.FailureCount > cm.maxFailureCount {
		return cm.keyRecoveryTime * 2
	}
	return cm.keyRecoveryTime
}

// 删除渠道后只清理无引用身份；多个渠道指向同一真实上游时共享故障记录。
func (cm *ConfigManager) pruneFailedKeysLocked() {
	active := make(map[string]bool)
	for _, set := range cm.config.channelSets() {
		for _, upstream := range *set.upstreams {
			if GetChannelStatus(&upstream) == ChannelStatusDeleted {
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
			cm.mu.Lock()
			now := time.Now()
			for key, failure := range cm.failedKeysCache {
				if now.Sub(failure.Timestamp) > cm.failureRecoveryTime(failure) {
					delete(cm.failedKeysCache, key)
					log.Printf("[Config-Key] 上游身份 %s 已从失败列表中恢复", key[:12])
				}
			}
			cm.mu.Unlock()
		}
	}
}

// ============== Fuzzy 模式相关方法 ==============

// GetFuzzyModeEnabled 获取 Fuzzy 模式状态
func (cm *ConfigManager) GetFuzzyModeEnabled() bool {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.config.FuzzyModeEnabled
}

// GetFuzzyModeEnabledForProtocol 按入口协议读取开关；旧配置沿用原全局状态。
func (cm *ConfigManager) GetFuzzyModeEnabledForProtocol(protocol string) bool {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.config.fuzzyModeForProtocol(protocol)
}

func (cfg *Config) fuzzyModeForProtocol(protocol string) bool {
	if enabled, ok := cfg.FuzzyModeByProtocol[protocol]; ok {
		return enabled
	}
	return cfg.FuzzyModeEnabled
}

// FuzzyModeSnapshot 在同一把读锁下取全局及各协议的有效值，返回的映射归调用方。
func (cm *ConfigManager) FuzzyModeSnapshot() (bool, map[string]bool) {
	cm.mu.RLock()
	defer cm.mu.RUnlock()

	sets := cm.config.channelSets()
	modes := make(map[string]bool, len(sets))
	for _, set := range sets {
		modes[set.kind] = cm.config.fuzzyModeForProtocol(set.kind)
	}
	return cm.config.FuzzyModeEnabled, modes
}

func validateFuzzyModeProtocols(candidate *Config) error {
	for protocol := range candidate.FuzzyModeByProtocol {
		if _, err := candidate.channelSetFor(protocol); err != nil {
			return fmt.Errorf("故障转移配置无效: %w", err)
		}
	}
	return nil
}

// SetFuzzyModeForProtocol 仅更新指定入口的开关，保存失败不污染其他协议的快照。
func (cm *ConfigManager) SetFuzzyModeForProtocol(protocol string, enabled bool) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	candidate := cloneConfig(cm.config)
	if _, err := candidate.channelSetFor(protocol); err != nil {
		return err
	}
	if candidate.FuzzyModeByProtocol == nil {
		candidate.FuzzyModeByProtocol = make(map[string]bool)
	}
	candidate.FuzzyModeByProtocol[protocol] = enabled
	return cm.saveConfigLocked(candidate)
}

// SetFuzzyModeEnabled 保留旧管理接口的全局设置语义，同时清除协议覆盖值。
func (cm *ConfigManager) SetFuzzyModeEnabled(enabled bool) error {
	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate := cloneConfig(cm.config)
	candidate.FuzzyModeEnabled = enabled
	candidate.FuzzyModeByProtocol = nil
	if err := cm.saveConfigLocked(candidate); err != nil {
		return err
	}

	status := "关闭"
	if enabled {
		status = "启用"
	}
	log.Printf("[Config-FuzzyMode] Fuzzy 模式已%s", status)
	return nil
}

// GetClaudeCodeDisguiseEnabled 获取 Messages 协议的全局伪装是否为 Claude Code。
func (cm *ConfigManager) GetClaudeCodeDisguiseEnabled() bool {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.config.ClientDisguiseIdentity("messages") == ClientDisguiseClaudeCode
}

// GetCodexDisguiseEnabled 获取 Responses 协议的全局伪装是否为 Codex。
func (cm *ConfigManager) GetCodexDisguiseEnabled() bool {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.config.ClientDisguiseIdentity("responses") == ClientDisguiseCodex
}

// ClientDisguiseByProtocolSnapshot 返回各入口协议当前生效的全局伪装身份副本。
func (cm *ConfigManager) ClientDisguiseByProtocolSnapshot() map[string]string {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	snapshot := make(map[string]string, len(ClientDisguiseProtocols))
	for _, protocol := range ClientDisguiseProtocols {
		snapshot[protocol] = cm.config.ClientDisguiseIdentity(protocol)
	}
	return snapshot
}

// SetClientDisguiseEnabled 兼容旧接口：开启时按协议选择默认身份，关闭时置为 off。
func (cm *ConfigManager) SetClientDisguiseEnabled(protocol string, enabled bool) error {
	identity := ClientDisguiseOff
	if enabled {
		if protocol == "messages" {
			identity = ClientDisguiseClaudeCode
		} else {
			identity = ClientDisguiseCodex
		}
	}
	return cm.SetClientDisguiseIdentity(protocol, identity)
}

// SetClientDisguiseIdentity 设置指定入口协议的全局伪装身份。
func (cm *ConfigManager) SetClientDisguiseIdentity(protocol, identity string) error {
	if !IsClientDisguiseProtocol(protocol) {
		return fmt.Errorf("不支持的伪装协议: %s", protocol)
	}
	identity = strings.TrimSpace(identity)
	if !IsClientDisguiseIdentity(identity) {
		return fmt.Errorf("不支持的伪装身份: %s", identity)
	}

	cm.mu.Lock()
	defer cm.mu.Unlock()

	candidate := cloneConfig(cm.config)
	if candidate.ClientDisguiseByProtocol == nil {
		candidate.ClientDisguiseByProtocol = make(map[string]string, len(ClientDisguiseProtocols))
	}
	candidate.ClientDisguiseByProtocol[protocol] = identity
	// 旧布尔字段只用于兼容旧版本读取，保持与新的单一身份配置一致。
	candidate.ClaudeCodeDisguiseEnabled = candidate.ClientDisguiseIdentity("messages") == ClientDisguiseClaudeCode
	candidate.CodexDisguiseEnabled = candidate.ClientDisguiseIdentity("responses") == ClientDisguiseCodex

	if err := cm.saveConfigLocked(candidate); err != nil {
		return err
	}

	log.Printf("[Config-ClientDisguise] %s 客户端伪装已设置为 %s", protocol, identity)
	return nil
}
