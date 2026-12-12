package config

import (
	"encoding/json"
	"fmt"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/protocol/codec"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"

	"github.com/fsnotify/fsnotify"
)

// ============== 核心类型定义 ==============

// UpstreamConfig 上游配置。字段按域拆分在 config_upstream_domains.go，
// 以匿名内嵌方式保持平铺字段访问与对外 JSON 键完全不变。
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
}

// UnmarshalJSON 只接受当前格式；旧映射由配置文件的版本迁移处理。
func (u *UpstreamConfig) UnmarshalJSON(data []byte) error {
	type upstreamConfigAlias UpstreamConfig
	alias := upstreamConfigAlias{UpstreamScheduling: UpstreamScheduling{MaxConcurrency: upstreamcontrol.DefaultConcurrency, MaxBranchConcurrency: DefaultBranchConcurrency}}
	fields := struct {
		*upstreamConfigAlias
		Retired           json.RawMessage `json:"compaction"`
		LegacyHTTPVersion json.RawMessage `json:"httpVersion"`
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
	if err := conversion.ValidateConversionReasoning(upstream); err != nil {
		return &ConfigError{Message: err.Error()}
	}
	return nil
}

// UpstreamUpdate 用于部分更新 UpstreamConfig。域子结构在 config_upstream_domains.go，
// nil 指针表示本次更新未传、不覆盖。
type UpstreamUpdate struct {
	ExpectedChannelID *string `json:"expectedChannelId,omitempty"`

	UpstreamUpdateKeepalive
	UpstreamUpdateIdentity
	UpstreamUpdateScheduling
	UpstreamUpdateModelRouting
	UpstreamUpdateImages
	UpstreamUpdateExtraParams
	UpstreamUpdateEmbeddings
	UpstreamUpdateVision
	UpstreamUpdateReasoning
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
	Schedules     ScheduleSettings    `json:"schedules"`
	Network       NetworkSettings     `json:"network"`
	AI            GlobalAISettings    `json:"ai"`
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

// GlobalAISettings 是网关内部功能共用的大模型入口。
// RetryOnFailure 开启后，在同协议池按成功率选择其他渠道模型。
type GlobalAISettings struct {
	Enabled        bool   `json:"enabled"`
	Protocol       string `json:"protocol"`
	ChannelID      string `json:"channelId"`
	Model          string `json:"model"`
	RetryOnFailure bool   `json:"retryOnFailure"`
}

func DefaultGlobalAISettings() GlobalAISettings {
	return GlobalAISettings{Enabled: false, Protocol: "chat", RetryOnFailure: true}
}

func NormalizeGlobalAISettings(settings GlobalAISettings) GlobalAISettings {
	settings.Protocol = strings.TrimSpace(settings.Protocol)
	settings.ChannelID = strings.TrimSpace(settings.ChannelID)
	settings.Model = strings.TrimSpace(settings.Model)
	if settings.Protocol == "" {
		settings.Protocol = "chat"
	}
	return settings
}

func ValidateGlobalAISettings(settings GlobalAISettings) error {
	settings = NormalizeGlobalAISettings(settings)
	switch settings.Protocol {
	case "messages", "responses", "chat", "gemini":
	default:
		return fmt.Errorf("全局 AI 协议无效: %q", settings.Protocol)
	}
	if len(settings.ChannelID) > 256 || len(settings.Model) > 256 || strings.ContainsAny(settings.ChannelID+settings.Model, "\r\n\x00") {
		return fmt.Errorf("全局 AI 渠道或模型不能超过 256 字节或包含控制字符")
	}
	if settings.Enabled && settings.ChannelID == "" {
		return fmt.Errorf("启用全局 AI 时必须选择默认渠道")
	}
	return nil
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
	// AntigravityVersion 自定义 Antigravity 伪装版本号，为空时跟随官方发行版或内置版本。
	AntigravityVersion string `json:"antigravityVersion"`
	// OpenCodeVersion 自定义 OpenCode 伪装版本号，为空时跟随 npm 或内置版本。
	OpenCodeVersion string `json:"opencodeVersion"`
	// AutoUpdateFromRegistry 是否定时同步四种客户端的官方最新版本（默认 true）。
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

// CredentialConfig 凭据检测设置。处置模式统一由 SensitiveData.Mode 决定。
type CredentialConfig struct {
	Enabled      bool     `json:"enabled"`
	EnabledRules []string `json:"enabledRules"`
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
		Credential: CredentialConfig{Enabled: false, EnabledRules: []string{}},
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
	Search        *SearchSettings `json:"search,omitempty"`
	SchemaVersion int             `json:"schemaVersion"`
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

	// 渠道级与 Key 级熔断总开关。仅作为未单独配置协议时的默认值；
	// 关闭后该协议不再依据失败率跳过渠道或 Key，但仍照常记录失败统计。
	CircuitBreakerEnabled    bool            `json:"circuitBreakerEnabled"`
	CircuitBreakerByProtocol map[string]bool `json:"circuitBreakerByProtocol,omitempty"`

	// 客户端伪装：按入口协议选择要伪装的身份（messages / responses / chat / gemini）。
	// 取值 off、claude-code、codex、antigravity、opencode；渠道选择“继承全局”时读取对应协议的值。
	ClientDisguiseByProtocol map[string]string `json:"clientDisguiseByProtocol,omitempty"`
	// 旧伪装布尔开关只在读取配置文件时接收，迁移后不进入运行时快照。
	legacyClaudeCodeDisguiseEnabled bool
	legacyCodexDisguiseEnabled      bool
	legacyDisguiseFieldsPresent     bool

	// Insights 是对话复盘与群聊设置，两个功能开关默认关闭。
	// omitzero 让零值结构体不落盘，加载时再补默认值；显式写入的 0 仍交给校验器拒绝。
	Insights InsightsSettings `json:"insights,omitzero"`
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
	mu                sync.RWMutex // 串行化配置写事务、重载与促销变更。
	published         atomic.Pointer[configSnapshot]
	failedMu          sync.RWMutex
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
	return cloned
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

// 未按入口配置时保留旧全局开关。
type protocolFlag bool

const (
	fuzzyModeFlag      protocolFlag = false
	circuitBreakerFlag protocolFlag = true
)

func (f protocolFlag) fields(cfg *Config) (*bool, *map[string]bool) {
	if f == circuitBreakerFlag {
		return &cfg.CircuitBreakerEnabled, &cfg.CircuitBreakerByProtocol
	}
	return &cfg.FuzzyModeEnabled, &cfg.FuzzyModeByProtocol
}

func protocolFlagEnabled(global bool, overrides map[string]bool, protocol string) bool {
	if enabled, ok := overrides[protocol]; ok {
		return enabled
	}
	return global
}

func (cm *ConfigManager) GetFuzzyModeEnabledForProtocol(protocol string) bool {
	cfg := &cm.readSnapshot().config
	return protocolFlagEnabled(cfg.FuzzyModeEnabled, cfg.FuzzyModeByProtocol, protocol)
}

func (cm *ConfigManager) GetCircuitBreakerEnabledForProtocol(protocol string) bool {
	cfg := &cm.readSnapshot().config
	return protocolFlagEnabled(cfg.CircuitBreakerEnabled, cfg.CircuitBreakerByProtocol, protocol)
}

func (cm *ConfigManager) FuzzyModeSnapshot() (bool, map[string]bool) {
	return cm.protocolFlagSnapshot(fuzzyModeFlag)
}

func (cm *ConfigManager) CircuitBreakerSnapshot() (bool, map[string]bool) {
	return cm.protocolFlagSnapshot(circuitBreakerFlag)
}

func (cm *ConfigManager) protocolFlagSnapshot(flag protocolFlag) (bool, map[string]bool) {
	cfg := &cm.readSnapshot().config
	global, overrides := flag.fields(cfg)
	sets := cfg.channelSets()
	modes := make(map[string]bool, len(sets))
	for _, set := range sets {
		modes[set.kind] = protocolFlagEnabled(*global, *overrides, set.kind)
	}
	return *global, modes
}

func validateProtocolFlags(candidate *Config) error {
	for _, spec := range [...]struct {
		overrides map[string]bool
		message   string
	}{
		{candidate.FuzzyModeByProtocol, "故障转移配置无效"},
		{candidate.CircuitBreakerByProtocol, "熔断开关配置无效"},
	} {
		for protocol := range spec.overrides {
			if _, err := candidate.channelSetFor(protocol); err != nil {
				return fmt.Errorf("%s: %w", spec.message, err)
			}
		}
	}
	return nil
}

func (cm *ConfigManager) SetFuzzyModeForProtocol(protocol string, enabled bool) error {
	return cm.setProtocolFlag(fuzzyModeFlag, &protocol, enabled)
}

func (cm *ConfigManager) SetFuzzyModeEnabled(enabled bool) error {
	return cm.setProtocolFlag(fuzzyModeFlag, nil, enabled)
}

func (cm *ConfigManager) SetCircuitBreakerForProtocol(protocol string, enabled bool) error {
	return cm.setProtocolFlag(circuitBreakerFlag, &protocol, enabled)
}

func (cm *ConfigManager) SetCircuitBreakerEnabled(enabled bool) error {
	return cm.setProtocolFlag(circuitBreakerFlag, nil, enabled)
}

func (cm *ConfigManager) setProtocolFlag(flag protocolFlag, protocol *string, enabled bool) error {
	if err := cm.mutateConfig(func(candidate *Config) error {
		global, overrides := flag.fields(candidate)
		if protocol == nil {
			*global, *overrides = enabled, nil
			return nil
		}
		if _, err := candidate.channelSetFor(*protocol); err != nil {
			return err
		}
		if *overrides == nil {
			*overrides = make(map[string]bool)
		}
		(*overrides)[*protocol] = enabled
		return nil
	}); err != nil {
		return err
	}

	status := "关闭"
	if enabled {
		status = "启用"
	}
	switch {
	case flag == fuzzyModeFlag && protocol == nil:
		log.Printf("[Config-FuzzyMode] Fuzzy 模式已%s", status)
	case flag == circuitBreakerFlag && protocol == nil:
		log.Printf("[Config-Circuit] 熔断机制已%s", status)
	case flag == circuitBreakerFlag:
		if !enabled {
			status = "禁用"
		}
		log.Printf("[Config-Circuit] %s 渠道熔断机制已%s", *protocol, status)
	}
	return nil
}

// ClientDisguiseByProtocolSnapshot 返回各入口协议当前生效的全局伪装身份副本。
func (cm *ConfigManager) ClientDisguiseByProtocolSnapshot() map[string]string {
	current := cm.readSnapshot()
	snapshot := make(map[string]string, len(ClientDisguiseProtocols))
	for _, protocol := range ClientDisguiseProtocols {
		snapshot[protocol] = current.config.ClientDisguiseIdentity(protocol)
	}
	return snapshot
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
	if protocol == "gemini" && identity != ClientDisguiseAntigravity {
		return fmt.Errorf("Gemini 入口固定伪装为 Antigravity CLI，不能设置为 %s", identity)
	}

	if err := cm.mutateConfig(func(candidate *Config) error {
		if candidate.ClientDisguiseByProtocol == nil {
			candidate.ClientDisguiseByProtocol = make(map[string]string, len(ClientDisguiseProtocols))
		}
		candidate.ClientDisguiseByProtocol[protocol] = identity
		return nil
	}); err != nil {
		return err
	}

	log.Printf("[Config-ClientDisguise] %s 客户端伪装已设置为 %s", protocol, identity)
	return nil
}
