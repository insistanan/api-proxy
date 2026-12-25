package config

import (
	"fmt"
	"strings"
)

// SettingsConfig 集中承载可由管理界面维护的全局设置，便于后续扩展其他设置分类。
type SettingsConfig struct {
	Schedules     ScheduleSettings    `json:"schedules"`
	Network       NetworkSettings     `json:"network"`
	AI            GlobalAISettings    `json:"ai"`
	ContentSafety ContentSafetyConfig `json:"contentSafety"`
	// Disguise 客户端伪装版本与自动同步设置。
	Disguise DisguiseSettings `json:"disguise"`
	// Gateway 请求、日志和存储策略。
	Gateway GatewaySettings `json:"gateway"`
	// Prompts 通用提示词版本库：集中维护一份可下发到各智能体客户端
	// （Claude Code / Codex / OpenCode / pi / DSH）全局提示词文件的提示词，
	// 带版本号与生效版本标记，由客户端配置页"一键配置提示词"消费。
	Prompts PromptSettings `json:"prompts"`
	// Extensions 保存项目 Skills 目录。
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
	if !IsConversationChannelKind(settings.Protocol) {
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
	// Allowlist 字符串级放行列表：精确条目与通配模式分开维护。
	// 与 Whitelist（按工具名放行 tool_result/tool_argument）语义不同，勿混用。
	Allowlist   AllowlistConfig   `json:"allowlist"`
	CustomRules CustomRulesConfig `json:"customRules"`
}

// AllowlistConfig 字符串级放行列表设置。
// Enabled 控制放行策略总开关；Entries / Patterns 为运行时与旧配置兼容字段，
// 装配层注入 AllowlistStore 后，放行条目统一保存在 SQLite，不随 config.json 导出或明文留存备份。
type AllowlistConfig struct {
	Enabled bool `json:"enabled"`
	// Entries 精确字面量放行条目（即使包含 '*' 也仅按完整字面值匹配）。
	Entries []string `json:"entries"`
	// Patterns 通配模式放行条目（支持 '*' 通配符，显式区分于精确字面量）。
	Patterns []string `json:"patterns,omitempty"`
}

// AllowlistRuleMode 表示单条放行规则的匹配语义。
type AllowlistRuleMode string

const (
	// AllowlistModeExact 精确字面量匹配（'*' 视为普通字符）。
	AllowlistModeExact AllowlistRuleMode = "exact"
	// AllowlistModeWildcard 通配模式匹配（'*' 匹配任意字符序列，禁止纯 '*'）。
	AllowlistModeWildcard AllowlistRuleMode = "wildcard"
)

// AllowlistEntrySnapshot 是精确值与通配模式的持久化快照视图。
type AllowlistEntrySnapshot struct {
	Entries  []string
	Patterns []string
}

// AllowlistStore 将内容安全放行条目持久化在 SQLite，避免原文明文落入 config.json 与导出/备份文件。
type AllowlistStore interface {
	LoadAllowlist() (AllowlistEntrySnapshot, error)
	ReplaceAllowlist(entries, patterns []string) error
}

// AllowlistAddResult 描述从拦截记录页或单条入口加入放行列表的完整结果。
type AllowlistAddResult struct {
	ConfirmationRevision  string            `json:"-"`
	Added                 bool              `json:"added"`
	AlreadyExists         bool              `json:"alreadyExists"`
	ReenabledAllowlist    bool              `json:"reenabledAllowlist"`
	ReenabledEntryCount   int               `json:"reenabledEntryCount"`
	ContentSafetyDisabled bool              `json:"contentSafetyDisabled"`
	AllowlistEnabled      bool              `json:"allowlistEnabled"`
	Mode                  AllowlistRuleMode `json:"mode"`
	EntryCount            int               `json:"entryCount"`
	PatternCount          int               `json:"patternCount"`
}

// AllowlistAddOptions 控制单条放行写入时的匹配模式与启用行为。
type AllowlistAddOptions struct {
	Mode                          AllowlistRuleMode
	EnableAllowlist               bool
	RequireConfirmation           bool
	ExpectedContentSafetyRevision string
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
	IPMaskScope string `json:"ipMaskScope"`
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
	// Protocol 为空或 chat 时使用对话渠道；decisions 使用 Decisions 池及原生格式。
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
			IPMaskScope:  SensitiveInfoIPMaskScopePublic,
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

// InsightsSettings 是对话复盘与群聊的持久化设置。
// 两项功能共用本地素材库，启用后才将对应会话内容发送给模型。
type InsightsSettings struct {
	// FallbackProtocol 仅供无唯一来源的任务使用；留空时必须报错，不跨池试探。
	FallbackProtocol string                    `json:"fallbackProtocol"`
	Review           InsightsReviewSettings    `json:"review"`
	GroupChat        InsightsGroupChatSettings `json:"groupChat"`
}

// InsightsReviewSettings 控制自动复盘与用户画像模型。
type InsightsReviewSettings struct {
	AutoEnabled bool `json:"autoEnabled"`
	// Model 指定用户画像模型；会话复盘使用会话自身模型。
	Model string `json:"model"`
}

// InsightsGroupChatSettings 控制群聊总开关、定时发言与调用预算。
type InsightsGroupChatSettings struct {
	Enabled         bool `json:"enabled"`
	TimedSpeech     bool `json:"timedSpeech"`
	IntervalMinutes int  `json:"intervalMinutes"`
	DailyCallLimit  int  `json:"dailyCallLimit"`
}

// DefaultInsightsSettings 返回开箱默认值：两项功能都关闭，避免在用户不知情时上传会话内容。
func DefaultInsightsSettings() InsightsSettings {
	return InsightsSettings{
		Review: InsightsReviewSettings{AutoEnabled: false},
		GroupChat: InsightsGroupChatSettings{
			Enabled:         false,
			TimedSpeech:     true,
			IntervalMinutes: 30,
			DailyCallLimit:  100,
		},
	}
}

// NormalizeInsightsSettings 只统一空白，不猜测用户意图。
func NormalizeInsightsSettings(settings InsightsSettings) InsightsSettings {
	settings.Review.Model = strings.TrimSpace(settings.Review.Model)
	settings.FallbackProtocol = strings.TrimSpace(settings.FallbackProtocol)
	return settings
}

// UnmarshalJSON 拒绝未知字段与 null 分组，避免拼错开关后误以为已经保存。
func (settings *InsightsSettings) UnmarshalJSON(data []byte) error {
	input := struct {
		FallbackProtocol string                     `json:"fallbackProtocol"`
		Review           *InsightsReviewSettings    `json:"review"`
		GroupChat        *InsightsGroupChatSettings `json:"groupChat"`
	}{settings.FallbackProtocol, new(settings.Review), new(settings.GroupChat)}
	if err := decodeStrictConfigJSON(data, &input); err != nil {
		return err
	}
	if input.Review == nil || input.GroupChat == nil {
		return fmt.Errorf("对话复盘设置分组不能为 null")
	}
	*settings = InsightsSettings{FallbackProtocol: input.FallbackProtocol, Review: *input.Review, GroupChat: *input.GroupChat}
	return nil
}

// ValidateInsightsSettings 拒绝越界值，避免后台 ticker 以异常间隔空转或突破调用预算。
func ValidateInsightsSettings(settings InsightsSettings) error {
	if settings.FallbackProtocol != "" && !IsConversationChannelKind(settings.FallbackProtocol) {
		return fmt.Errorf("无来源任务入口协议必须为 messages、responses、chat 或 gemini")
	}
	chat := settings.GroupChat
	if chat.IntervalMinutes < 5 || chat.IntervalMinutes > 1440 {
		return fmt.Errorf("群聊发言间隔必须为 5–1440 分钟")
	}
	if chat.DailyCallLimit < 1 || chat.DailyCallLimit > 1000 {
		return fmt.Errorf("群聊每日调用上限必须为 1–1000 次")
	}
	return nil
}

// GetInsightsSettings 返回深拷贝后的设置快照。
func (cm *ConfigManager) GetInsightsSettings() InsightsSettings {
	snapshot := cm.readSnapshot()
	return snapshot.config.Insights
}

// UpdateInsightsSettings 原子替换设置分组；与渠道配置共用同一次保存事务。
func (cm *ConfigManager) UpdateInsightsSettings(settings InsightsSettings) error {
	return cm.mutateConfig(func(candidate *Config) error {
		candidate.Insights = NormalizeInsightsSettings(settings)
		return nil
	})
}
