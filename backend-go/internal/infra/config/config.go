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

	// AllowlistCommitID 标识最近一次同时改写配置与 SQLite 放行条目的提交。
	AllowlistCommitID string `json:"allowlistCommitId,omitempty"`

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
	allowlistStore           AllowlistStore
	allowlistRecoveryPending bool
	allowlistReady           bool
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
