package config

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mar0ls/go-sysproxy"
	"golang.org/x/net/http/httpproxy"
)

var errAllowlistNoChange = errors.New("allowlist unchanged")

// ErrAllowlistEnableConfirm 表示列表已关闭，尚未确认是否启用。
var ErrAllowlistEnableConfirm = errors.New("放行列表当前关闭，请选择只保存条目或同时启用列表")

func proxyConfigErrorf(format string, args ...interface{}) error {
	return &ConfigError{Message: fmt.Sprintf(format, args...)}
}

const (
	ProxyModeInherit = "inherit"
	ProxyModeDirect  = "direct"
	ProxyModeCustom  = "custom"
)

// ValidateProxyURL 验证 HTTP Transport 支持的代理地址。
func ValidateProxyURL(rawURL string) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}

	parsed, err := url.Parse(rawURL)
	if err != nil {
		return proxyConfigErrorf("代理地址格式无效")
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return proxyConfigErrorf("代理地址必须包含协议和主机，例如 http://127.0.0.1:7897")
	}
	if parsed.Hostname() == "" {
		return proxyConfigErrorf("代理地址必须包含有效主机")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return proxyConfigErrorf("不支持的代理协议 %q，仅支持 http、https、socks5 和 socks5h", parsed.Scheme)
	}
	if parsed.Fragment != "" || parsed.RawQuery != "" {
		return proxyConfigErrorf("代理地址不能包含查询参数或片段")
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return proxyConfigErrorf("代理地址不能包含路径")
	}
	return nil
}

func normalizeProxyMode(mode string) string {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		return ProxyModeInherit
	}
	return mode
}

func normalizeUpstreamProxyConfig(upstream *UpstreamConfig) {
	if upstream == nil {
		return
	}
	upstream.ProxyMode = normalizeProxyMode(upstream.ProxyMode)
	upstream.ProxyURL = strings.TrimSpace(upstream.ProxyURL)
	if upstream.ProxyMode != ProxyModeCustom {
		upstream.ProxyURL = ""
	}
}

func validateUpstreamProxyConfig(upstream *UpstreamConfig) error {
	if upstream == nil {
		return proxyConfigErrorf("渠道配置不能为空")
	}
	if err := ValidateReasoningOptions(upstream); err != nil {
		return err
	}
	switch normalizeProxyMode(upstream.ProxyMode) {
	case ProxyModeInherit, ProxyModeDirect:
		return nil
	case ProxyModeCustom:
		if strings.TrimSpace(upstream.ProxyURL) == "" {
			return proxyConfigErrorf("使用独立代理时必须填写代理地址")
		}
		if err := ValidateProxyURL(upstream.ProxyURL); err != nil {
			return fmt.Errorf("渠道代理配置无效: %w", err)
		}
		return nil
	default:
		return proxyConfigErrorf("不支持的渠道代理模式 %q", upstream.ProxyMode)
	}
}

// ResolveUpstreamProxyURL 解析渠道最终使用的代理地址；空字符串表示直连。
func (cm *ConfigManager) ResolveUpstreamProxyURL(upstream *UpstreamConfig) (string, error) {
	return cm.resolveUpstreamProxyURL(upstream, sysproxy.GetConfigContext)
}

func (cm *ConfigManager) resolveUpstreamProxyURL(
	upstream *UpstreamConfig,
	readSystemProxy func(context.Context) (sysproxy.ProxyConfig, error),
) (string, error) {
	if upstream == nil {
		return "", proxyConfigErrorf("无法解析空渠道的代理配置")
	}
	if upstream.BuiltinProvider == "kilo" {
		// 在选择连接池前读取，系统代理切换后下一次请求即可使用新地址。
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		settings, err := readSystemProxy(ctx)
		if ctx.Err() != nil {
			return "", fmt.Errorf("读取系统代理超时: %w", ctx.Err())
		}
		if errors.Is(err, sysproxy.ErrProxyNotEnabled) || errors.Is(err, sysproxy.ErrProxyNotSet) {
			return "", nil
		}
		if err != nil {
			return "", fmt.Errorf("读取系统代理失败: %w", err)
		}
		return kiloProxyURL(upstream.BaseURL, settings)
	}

	switch normalizeProxyMode(upstream.ProxyMode) {
	case ProxyModeDirect:
		return "", nil
	case ProxyModeCustom:
		if err := validateUpstreamProxyConfig(upstream); err != nil {
			return "", err
		}
		return strings.TrimSpace(upstream.ProxyURL), nil
	case ProxyModeInherit:
		network := cm.readSnapshot().config.Settings.Network
		// 全局代理开关未启用时按直连处理，避免残留的代理地址强制走代理
		if !network.UpstreamProxyEnabled {
			return "", nil
		}
		proxyURL := strings.TrimSpace(network.UpstreamProxyURL)
		if err := ValidateProxyURL(proxyURL); err != nil {
			return "", fmt.Errorf("全局上游代理配置无效: %w", err)
		}
		return proxyURL, nil
	default:
		return "", proxyConfigErrorf("不支持的渠道代理模式 %q", upstream.ProxyMode)
	}
}

func kiloProxyURL(rawURL string, settings sysproxy.ProxyConfig) (string, error) {
	proxy := cmp.Or(settings.HTTPS, settings.SOCKS)
	if proxy == "" {
		if settings.PAC != "" {
			return "", errors.New("Kilo 暂不支持系统 PAC 脚本，请使用手动代理")
		}
		return "", nil
	}
	if err := ValidateProxyURL(proxy); err != nil {
		return "", fmt.Errorf("系统代理地址无效: %w", err)
	}
	target, err := url.Parse(rawURL)
	if err != nil {
		return "", fmt.Errorf("解析 Kilo 地址失败: %w", err)
	}
	policy := httpproxy.Config{HTTPSProxy: proxy, NoProxy: strings.ReplaceAll(settings.NoProxy, ";", ",")}
	selected, err := policy.ProxyFunc()(target)
	if err != nil || selected == nil {
		return "", err
	}
	return selected.String(), nil
}

func (cm *ConfigManager) GetSettings() SettingsConfig {
	snapshot := cm.readSnapshot()
	return cloneSettingsConfig(snapshot.config.Settings)
}

func (cm *ConfigManager) GetGlobalAISettings() GlobalAISettings {
	return NormalizeGlobalAISettings(cm.readSnapshot().config.Settings.AI)
}

// GetContentSafetyConfig 只复制安全策略，避免请求检查复制无关的提示词设置。
func (cm *ConfigManager) GetContentSafetyConfig() ContentSafetyConfig {
	snapshot := cm.readSnapshot()
	return cloneContentSafetyConfig(snapshot.config.Settings.ContentSafety)
}

// ContentSafetyRevision 返回内容安全配置的单调递增版本号，供调用方做零拷贝变更检测。
func (cm *ConfigManager) ContentSafetyRevision() uint64 {
	return cm.readSnapshot().contentSafetyRevision
}

// GetContentSafetySnapshot 返回同一快照版本的内容安全策略与单调版本号。
func (cm *ConfigManager) GetContentSafetySnapshot() (ContentSafetyConfig, uint64) {
	snapshot := cm.readSnapshot()
	return cloneContentSafetyConfig(snapshot.config.Settings.ContentSafety), snapshot.contentSafetyRevision
}

// UpdateSettings 原子更新可由管理界面维护的全部全局设置。
func (cm *ConfigManager) UpdateSettings(settings SettingsConfig) error {
	settings.Disguise = normalizeDisguiseSettings(settings.Disguise)
	settings.Network.UpstreamProxyURL = strings.TrimSpace(settings.Network.UpstreamProxyURL)
	settings.Extensions = NormalizeExtensionsSettings(settings.Extensions)
	settings = cloneSettingsConfig(settings)

	return cm.mutateConfig(func(candidate *Config) error {
		candidate.Settings = settings
		return nil
	})
}

// normalizeDisguiseSettings 规整伪装设置：trim 版本号、清洗指纹正则列表（去空行）。
// 校验（版本格式、正则编译）由 validateSettings / ValidateDisguiseSettings 负责。
func normalizeDisguiseSettings(disguise DisguiseSettings) DisguiseSettings {
	disguise.ClaudeCodeVersion = strings.TrimSpace(disguise.ClaudeCodeVersion)
	disguise.CodexVersion = strings.TrimSpace(disguise.CodexVersion)
	disguise.AntigravityVersion = strings.TrimSpace(disguise.AntigravityVersion)
	disguise.OpenCodeVersion = strings.TrimSpace(disguise.OpenCodeVersion)
	patterns := make([]string, 0, len(disguise.IdentityPatterns))
	for _, pattern := range disguise.IdentityPatterns {
		pattern = strings.TrimSpace(pattern)
		if pattern != "" {
			patterns = append(patterns, pattern)
		}
	}
	disguise.IdentityPatterns = patterns
	return disguise
}

// ContentSafetyFingerprint 计算内容安全配置的规范内容摘要，用于跨页签、跨重启与热重载的乐观并发校验。
func ContentSafetyFingerprint(cfg ContentSafetyConfig) (string, error) {
	data, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("计算内容安全设置版本失败: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// SettingsPatch 仅替换已提交分类；Gateway 保留分类内的部分更新语义。
type SettingsPatch struct {
	Network                       *NetworkSettings     `json:"network"`
	AI                            *GlobalAISettings    `json:"ai"`
	ContentSafety                 *ContentSafetyConfig `json:"contentSafety"`
	ExpectedContentSafetyRevision *string              `json:"expectedContentSafetyRevision,omitempty"`
	Disguise                      *DisguiseSettings    `json:"disguise"`
	Gateway                       *json.RawMessage     `json:"gateway"`
	Prompts                       *PromptSettings      `json:"prompts"`
	Extensions                    *ExtensionsSettings  `json:"extensions"`
	Schedules                     *ScheduleSettings    `json:"schedules"`

	// 目录迁移先于配置提交，提交时必须仍对应同一份扩展设置。
	ExpectedExtensions *ExtensionsSettings `json:"-"`
}

func (p *SettingsPatch) UnmarshalJSON(data []byte) error {
	type plain SettingsPatch
	return decodeStrictConfigJSON(data, (*plain)(p))
}

func (cm *ConfigManager) PatchSettings(patch SettingsPatch) error {
	return cm.mutateConfig(func(candidate *Config) error {
		if patch.ExpectedExtensions != nil && *patch.ExpectedExtensions != candidate.Settings.Extensions {
			return fmt.Errorf("扩展设置已变化，请刷新后重试: %w", ErrConfigConflict)
		}
		if patch.ContentSafety != nil && patch.ExpectedContentSafetyRevision != nil {
			currentRev, err := ContentSafetyFingerprint(candidate.Settings.ContentSafety)
			if err != nil {
				return err
			}
			if strings.TrimSpace(*patch.ExpectedContentSafetyRevision) != currentRev {
				return fmt.Errorf("内容安全设置已被其他页面或操作更新，请先刷新核对后再保存: %w", ErrConfigConflict)
			}
		}
		if patch.Network == nil && patch.AI == nil && patch.ContentSafety == nil && patch.Disguise == nil && patch.Gateway == nil && patch.Prompts == nil && patch.Extensions == nil && patch.Schedules == nil {
			return proxyConfigErrorf("至少需要提交一个设置分类")
		}
		settings := &candidate.Settings
		if patch.Network != nil {
			settings.Network = *patch.Network
			settings.Network.UpstreamProxyURL = strings.TrimSpace(settings.Network.UpstreamProxyURL)
		}
		if patch.AI != nil {
			settings.AI = NormalizeGlobalAISettings(*patch.AI)
		}
		if patch.ContentSafety != nil {
			settings.ContentSafety = *patch.ContentSafety
		}
		if patch.Disguise != nil {
			settings.Disguise = normalizeDisguiseSettings(*patch.Disguise)
		}
		if patch.Gateway != nil {
			if err := decodeStrictConfigJSON(*patch.Gateway, &settings.Gateway); err != nil {
				return proxyConfigErrorf("无效的请求与日志设置: %v", err)
			}
		}
		if patch.Prompts != nil {
			settings.Prompts = NormalizePromptSettings(*patch.Prompts, settings.Prompts)
		}
		if patch.Extensions != nil {
			settings.Extensions = NormalizeExtensionsSettings(*patch.Extensions)
		}
		if patch.Schedules != nil {
			settings.Schedules = *patch.Schedules
			settings.Schedules.Fingerprint.Protocols = slices.Clone(patch.Schedules.Fingerprint.Protocols)
		}
		return nil
	})
}

// UpdateNetworkSettings 全量设置网络分组。
// 传入空 UpstreamProxyURL 表示清空全局代理地址；是否实际生效由
// ResolveUpstreamProxyURL 依据 UpstreamProxyEnabled 开关统一判定。
func (cm *ConfigManager) UpdateNetworkSettings(settings NetworkSettings) error {
	settings.UpstreamProxyURL = strings.TrimSpace(settings.UpstreamProxyURL)
	if err := ValidateProxyURL(settings.UpstreamProxyURL); err != nil {
		return err
	}

	return cm.mutateConfig(func(candidate *Config) error {
		candidate.Settings.Network = settings
		return nil
	})
}

// ValidateContentSafetyConfig 校验内容安全规则选择，拒绝未知、空白或重复配置。
func ValidateContentSafetyConfig(settings ContentSafetyConfig) error {
	if !settings.Enabled {
		// 关闭时只保存规则草稿；再次启用前完整校验。
		return nil
	}
	if err := validateSensitiveDataMode(settings.SensitiveData.Mode); err != nil {
		return err
	}
	if settings.SensitiveWord.Enabled &&
		!settings.SensitiveWord.PornographyEnabled &&
		!settings.SensitiveWord.GamblingEnabled &&
		!settings.SensitiveWord.DrugsEnabled &&
		!settings.SensitiveWord.ViolenceTerrorEnabled &&
		!settings.SensitiveWord.PoliticalEnabled &&
		!settings.SensitiveWord.IllegalCrimeEnabled &&
		len(settings.SensitiveWord.CustomWords) == 0 {
		return proxyConfigErrorf("敏感词检测已启用，但未选择任何分类或自定义词")
	}
	if err := validateRuleSelection("敏感信息", settings.SensitiveInfo.Enabled, settings.SensitiveInfo.EnabledRules, &settings.SensitiveInfo.Mode,
		SensitiveInfoRulePhone, SensitiveInfoRuleIDCard, SensitiveInfoRuleEmail, SensitiveInfoRuleIPAddress, SensitiveInfoRuleBankCard); err != nil {
		return err
	}
	if err := validateIPMaskScope(settings.SensitiveInfo.IPMaskScope); err != nil {
		return err
	}
	if err := validateRuleSelection("凭据", settings.Credential.Enabled, settings.Credential.EnabledRules, nil,
		CredentialRuleAPIKey, CredentialRuleNamedSecret, CredentialRulePrivateKey, CredentialRuleConnectionString, CredentialRuleHighEntropy); err != nil {
		return err
	}
	if err := validateRuleSelection("危险命令", settings.DangerousCmd.Enabled, settings.DangerousCmd.EnabledRules, nil,
		DangerousCmdRuleDestructive, DangerousCmdRuleDownloadExecute, DangerousCmdRuleReverseShell, DangerousCmdRulePrivilegeEscalation, DangerousCmdRuleEnvironmentTampering); err != nil {
		return err
	}
	if err := validateDangerousCmdAIGate(settings.DangerousCmd); err != nil {
		return err
	}
	if err := validateAllowlistConfig(settings.Allowlist); err != nil {
		return err
	}
	if err := validateCustomRulesConfig(settings.CustomRules, settings.SensitiveData.Mode); err != nil {
		return err
	}

	seenWords := make(map[string]struct{}, len(settings.SensitiveWord.CustomWords))
	for _, word := range settings.SensitiveWord.CustomWords {
		if strings.TrimSpace(word) == "" {
			return proxyConfigErrorf("自定义敏感词不能为空")
		}
		if _, exists := seenWords[word]; exists {
			return proxyConfigErrorf("自定义敏感词 %q 重复", word)
		}
		seenWords[word] = struct{}{}
	}
	if err := validateWhitelistConfig(settings.Whitelist); err != nil {
		return err
	}
	return nil
}

func validateSensitiveDataMode(mode string) error {
	switch mode {
	case ContentSafetyModeBlock, ContentSafetyModeMask:
		return nil
	default:
		return proxyConfigErrorf("敏感数据处置模式必须是 block 或 mask，当前为 %q", mode)
	}
}

// validateDangerousCmdAIGate 校验危险命令 AI 闸门设置。
// 闸门依赖危险命令检测本体：本体关闭时闸门一并拒绝，避免"闸门开了却永远不触发"的假配置。
func validateDangerousCmdAIGate(cmd DangerousCmdConfig) error {
	switch cmd.AIGate.Protocol {
	case "", "chat", "decisions", "systemone":
	default:
		return proxyConfigErrorf("危险命令审批协议无效: %q", cmd.AIGate.Protocol)
	}
	if len(cmd.AIGate.Model) > 256 || strings.ContainsAny(cmd.AIGate.Model, "\r\n\x00") {
		return proxyConfigErrorf("危险命令审批模型不能超过 256 字节或包含换行、空字符")
	}
	if !cmd.AIGate.Enabled {
		return nil
	}
	if !cmd.Enabled {
		return proxyConfigErrorf("危险命令 AI 闸门依赖危险命令检测：请先启用危险命令检测")
	}
	if cmd.AIGate.WaitSeconds == 0 {
		return nil // 0 表示使用默认值
	}
	if cmd.AIGate.WaitSeconds < 3 || cmd.AIGate.WaitSeconds > 120 {
		return proxyConfigErrorf("危险命令 AI 闸门等待秒数必须在 3 到 120 之间，当前为 %d", cmd.AIGate.WaitSeconds)
	}
	return nil
}

const (
	MaxAllowlistEntryRunes = 256
	MaxAllowlistTotalItems = 1000
)

// ValidateAllowlistItem 统一校验单条放行规则的合法性（单条添加与整表保存共用）。
// mode 为 AllowlistModeExact 时按字面量语义校验：条目中的 '*' 视为普通字符，
// 因此历史遗留的纯 '*' 条目也只是匹配字面星号，不会扩大放行范围；
// mode 为 AllowlistModeWildcard 时必须包含 '*'，且拒绝仅由 '*' 组成的模式，
// 避免一键放行任意文本。
func ValidateAllowlistItem(entry string, mode AllowlistRuleMode) error {
	if strings.TrimSpace(entry) == "" {
		return proxyConfigErrorf("放行条目不能为空或纯空白")
	}
	if utf8.RuneCountInString(entry) > MaxAllowlistEntryRunes {
		return proxyConfigErrorf("单条放行条目不能超过 %d 个字符", MaxAllowlistEntryRunes)
	}
	switch mode {
	case AllowlistModeExact:
		return nil
	case AllowlistModeWildcard:
		if !strings.ContainsRune(entry, '*') {
			return proxyConfigErrorf("通配模式必须包含 '*' 通配符")
		}
		if strings.Trim(entry, "*") == "" {
			return proxyConfigErrorf("通配模式不能仅包含通配符 '*'")
		}
		return nil
	default:
		return proxyConfigErrorf("不支持的放行模式 %q", mode)
	}
}

// AddContentSafetyAllowlistEntry 按默认精确字面量模式幂等加入放行列表，并在列表关闭时启用它。
// 新调用方需要区分确认状态或通配模式时，请使用 AddContentSafetyAllowlistEntryWithOptions。
func (cm *ConfigManager) AddContentSafetyAllowlistEntry(entry string) (bool, error) {
	result, err := cm.AddContentSafetyAllowlistEntryWithOptions(entry, AllowlistAddOptions{
		Mode:            AllowlistModeExact,
		EnableAllowlist: true,
	})
	return result.Added, err
}

// AddContentSafetyAllowlistEntryWithOptions 按指定模式（exact/wildcard）将单条规则幂等加入放行列表。
// 始终返回结构化结果，区分新增、已存在、是否重新启用了放行列表（以及连带启用的旧条目数）和内容安全总开关状态。
// 当规则已存在且无需改变开关状态时，不触发磁盘或 SQLite 写入。
func (cm *ConfigManager) AddContentSafetyAllowlistEntryWithOptions(entry string, opts AllowlistAddOptions) (AllowlistAddResult, error) {
	mode := opts.Mode
	if mode == "" {
		mode = AllowlistModeExact
	}
	if err := ValidateAllowlistItem(entry, mode); err != nil {
		return AllowlistAddResult{Mode: mode}, err
	}
	result := AllowlistAddResult{Mode: mode}
	err := cm.mutateConfig(func(candidate *Config) error {
		safety := &candidate.Settings.ContentSafety
		allow := &safety.Allowlist
		// 弹窗打开期间，另一页可能修改规则或开启列表。“只保存”也不能意外放行。
		wasEnabled := allow.Enabled
		previousTotal := len(allow.Entries) + len(allow.Patterns)
		needEnable := opts.EnableAllowlist && !wasEnabled
		needConfirmation := needEnable && opts.RequireConfirmation
		if expected := opts.ExpectedContentSafetyRevision; expected != "" || needConfirmation {
			revision, err := ContentSafetyFingerprint(*safety)
			if err != nil {
				return err
			}
			if expected != "" && expected != revision {
				return fmt.Errorf("内容安全设置已变化，请重新核对后再加入放行列表: %w", ErrConfigConflict)
			}
			if needConfirmation {
				result.ReenabledEntryCount = previousTotal
				result.ConfirmationRevision = revision
				return ErrAllowlistEnableConfirm
			}
		}

		var exists bool
		if mode == AllowlistModeWildcard {
			exists = slices.Contains(allow.Patterns, entry)
		} else {
			exists = slices.Contains(allow.Entries, entry)
		}
		result.AlreadyExists = exists
		result.ContentSafetyDisabled = !safety.Enabled
		result.AllowlistEnabled = wasEnabled || needEnable
		if needEnable {
			result.ReenabledAllowlist = true
			result.ReenabledEntryCount = previousTotal
		}
		if exists && !needEnable {
			result.EntryCount = len(allow.Entries)
			result.PatternCount = len(allow.Patterns)
			return errAllowlistNoChange
		}
		if needEnable {
			allow.Enabled = true
		}
		if !exists {
			if mode == AllowlistModeWildcard {
				allow.Patterns = append(allow.Patterns, entry)
			} else {
				allow.Entries = append(allow.Entries, entry)
			}
			result.Added = true
		}
		result.EntryCount = len(allow.Entries)
		result.PatternCount = len(allow.Patterns)
		// 列表关闭时仅保存草稿，不做整表校验；开启时校验全部条目。
		return validateAllowlistConfig(*allow)
	})
	if errors.Is(err, errAllowlistNoChange) {
		return result, nil
	}
	return result, err
}

// validateAllowlistConfig 校验内容安全启用时的放行列表设置。
func validateAllowlistConfig(allowlist AllowlistConfig) error {
	if !allowlist.Enabled {
		return nil
	}
	return validateAllowlistList(allowlist)
}

// validateAllowlistList 统一校验精确条目与通配模式列表：按位置定位错误，避免原文/重复值泄漏到报错文本。
func validateAllowlistList(allowlist AllowlistConfig) error {
	total := len(allowlist.Entries) + len(allowlist.Patterns)
	if total > MaxAllowlistTotalItems {
		return proxyConfigErrorf("放行列表最多 %d 条（精确值与通配模式合计），当前 %d 条", MaxAllowlistTotalItems, total)
	}
	seenEntries := make(map[string]struct{}, len(allowlist.Entries))
	for i, entry := range allowlist.Entries {
		if err := ValidateAllowlistItem(entry, AllowlistModeExact); err != nil {
			return fmt.Errorf("第 %d 条精确放行值无效：%w", i+1, err)
		}
		if _, exists := seenEntries[entry]; exists {
			return proxyConfigErrorf("第 %d 条精确放行值与先前条目重复", i+1)
		}
		seenEntries[entry] = struct{}{}
	}
	seenPatterns := make(map[string]struct{}, len(allowlist.Patterns))
	for i, pattern := range allowlist.Patterns {
		if err := ValidateAllowlistItem(pattern, AllowlistModeWildcard); err != nil {
			return fmt.Errorf("第 %d 条通配模式无效：%w", i+1, err)
		}
		if _, exists := seenPatterns[pattern]; exists {
			return proxyConfigErrorf("第 %d 条通配模式与先前条目重复", i+1)
		}
		seenPatterns[pattern] = struct{}{}
	}
	return nil
}

// validateCustomRulesConfig 校验自定义检测规则。
// 自定义规则只有可逆脱敏一种处置，sensitiveData.mode=block 下启用属于假配置，直接拒绝。
func validateCustomRulesConfig(rules CustomRulesConfig, sensitiveDataMode string) error {
	if !rules.Enabled {
		return nil
	}
	if sensitiveDataMode != ContentSafetyModeMask {
		return proxyConfigErrorf("自定义检测规则依赖可逆脱敏：请将敏感数据处置切换为可逆脱敏（当前 %q）", sensitiveDataMode)
	}
	if len(rules.Rules) == 0 {
		return proxyConfigErrorf("自定义检测规则已启用，但没有配置任何规则")
	}
	if len(rules.Rules) > 50 {
		return proxyConfigErrorf("自定义检测规则最多 50 条，当前 %d 条", len(rules.Rules))
	}
	seenNames := make(map[string]struct{}, len(rules.Rules))
	seenTypes := make(map[string]struct{}, len(rules.Rules))
	for _, rule := range rules.Rules {
		if strings.TrimSpace(rule.Name) == "" {
			return proxyConfigErrorf("自定义规则名不能为空")
		}
		if utf8.RuneCountInString(rule.Name) > 64 {
			return proxyConfigErrorf("自定义规则名不能超过 64 个字符")
		}
		if _, exists := seenNames[rule.Name]; exists {
			return proxyConfigErrorf("自定义规则名 %q 重复", rule.Name)
		}
		seenNames[rule.Name] = struct{}{}
		typeName := strings.TrimSpace(rule.Type)
		if typeName == "" {
			return proxyConfigErrorf("自定义规则 %q 缺少占位符类型前缀", rule.Name)
		}
		if !validCustomRuleType(typeName) {
			return proxyConfigErrorf("自定义规则 %q 的类型前缀 %q 只能包含大写字母、数字和下划线（1-16 位）", rule.Name, typeName)
		}
		if _, exists := seenTypes[typeName]; exists {
			return proxyConfigErrorf("自定义规则类型前缀 %q 重复", typeName)
		}
		seenTypes[typeName] = struct{}{}
		if strings.TrimSpace(rule.Pattern) == "" {
			return proxyConfigErrorf("自定义规则 %q 缺少正则表达式", rule.Name)
		}
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			return proxyConfigErrorf("自定义规则 %q 的正则无法编译: %v", rule.Name, err)
		}
	}
	return nil
}

func validCustomRuleType(value string) bool {
	if len(value) < 1 || len(value) > 16 {
		return false
	}
	for _, current := range value {
		if current >= 'A' && current <= 'Z' || current >= '0' && current <= '9' || current == '_' {
			continue
		}
		return false
	}
	return true
}

func validateWhitelistConfig(settings WhitelistConfig) error {
	if !settings.Enabled {
		return nil
	}
	seen := make(map[string]struct{}, len(settings.ToolNames))
	for _, name := range settings.ToolNames {
		name = strings.TrimSpace(name)
		if name == "" {
			return proxyConfigErrorf("白名单工具名不能为空")
		}
		if _, exists := seen[name]; exists {
			return proxyConfigErrorf("白名单工具名 %q 重复", name)
		}
		seen[name] = struct{}{}
	}
	if len(seen) == 0 {
		return proxyConfigErrorf("白名单已启用，但未配置任何工具名")
	}
	return nil
}

func validateSafetyMode(label, mode string, allowMask bool) error {
	switch mode {
	case ContentSafetyModeAudit, ContentSafetyModeBlock:
		return nil
	case ContentSafetyModeMask:
		if allowMask {
			return nil
		}
	}
	return proxyConfigErrorf("%s处理模式 %q 无效", label, mode)
}

func validateIPMaskScope(scope string) error {
	switch strings.TrimSpace(scope) {
	case SensitiveInfoIPMaskScopePublic, SensitiveInfoIPMaskScopeAll:
		return nil
	case "":
		return proxyConfigErrorf("IP 掩码范围不能为空")
	default:
		return proxyConfigErrorf("不支持的 IP 掩码范围 %q", scope)
	}
}

func validateRuleSelection(label string, enabled bool, rules []string, mode *string, allowed ...string) error {
	if enabled && len(rules) == 0 {
		return proxyConfigErrorf("%s已启用，但未选择任何规则", label)
	}
	if mode != nil {
		if err := validateSafetyMode(label, *mode, true); err != nil {
			return err
		}
	}
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		if strings.TrimSpace(rule) == "" {
			return proxyConfigErrorf("%s规则名不能为空", label)
		}
		if !slices.Contains(allowed, rule) {
			return proxyConfigErrorf("不支持的%s规则 %q", label, rule)
		}
		if _, exists := seen[rule]; exists {
			return proxyConfigErrorf("%s规则 %q 重复", label, rule)
		}
		seen[rule] = struct{}{}
	}
	return nil
}

// ValidatePromptSettings 校验通用提示词版本库：版本号非空且不重复、
// 条目数与单条内容不超上限、生效版本必须指向已存在的版本。
// 调用前应先经 NormalizePromptSettings 归一化（trim + 刷新 UpdatedAt），
// 本函数只做拒绝性校验，不修改入参。
func ValidatePromptSettings(prompts PromptSettings) error {
	if len(prompts.Entries) > maxPromptEntries {
		return proxyConfigErrorf("通用提示词最多 %d 个版本，当前 %d 个", maxPromptEntries, len(prompts.Entries))
	}
	seen := make(map[string]struct{}, len(prompts.Entries))
	for _, entry := range prompts.Entries {
		version := strings.TrimSpace(entry.Version)
		if version == "" {
			return proxyConfigErrorf("通用提示词版本号不能为空")
		}
		if utf8.RuneCountInString(version) > maxPromptVersionLen {
			return proxyConfigErrorf("通用提示词版本号 %q 不能超过 %d 个字符", version, maxPromptVersionLen)
		}
		if utf8.RuneCountInString(entry.Note) > maxPromptNoteLen {
			return proxyConfigErrorf("通用提示词 %q 的备注不能超过 %d 个字符", version, maxPromptNoteLen)
		}
		if len(entry.Content) > maxPromptContentByte {
			return proxyConfigErrorf("通用提示词 %q 的内容不能超过 1 MiB", version)
		}
		if _, exists := seen[version]; exists {
			return proxyConfigErrorf("通用提示词版本号 %q 重复", version)
		}
		seen[version] = struct{}{}
	}
	if active := strings.TrimSpace(prompts.ActiveVersion); active != "" {
		if _, exists := seen[active]; !exists {
			return proxyConfigErrorf("生效版本 %q 不存在，请先创建该版本或清空生效版本", active)
		}
	}
	return nil
}

// NormalizePromptSettings 归一化通用提示词版本库：trim 版本号与备注、
// 刷新 UpdatedAt。内容（Content）原样保留（包括空内容——空版本允许保存，
// 作为占位草稿）。previous 为保存前的旧版本库：版本号、备注与内容均未变化的
// 条目保留旧 UpdatedAt，避免无关保存把全部条目时间戳刷成"刚改过"。
// 返回新切片，不修改入参。
func NormalizePromptSettings(prompts, previous PromptSettings) PromptSettings {
	normalized := PromptSettings{
		Entries:       make([]PromptEntry, 0, len(prompts.Entries)),
		ActiveVersion: strings.TrimSpace(prompts.ActiveVersion),
	}
	for _, entry := range prompts.Entries {
		entry.Version = strings.TrimSpace(entry.Version)
		entry.Note = strings.TrimSpace(entry.Note)
		entry.UpdatedAt = time.Now().UnixMilli()
		for _, old := range previous.Entries {
			if old.Version == entry.Version && old.Note == entry.Note && old.Content == entry.Content {
				entry.UpdatedAt = old.UpdatedAt
				break
			}
		}
		normalized.Entries = append(normalized.Entries, entry)
	}
	return normalized
}

func cloneSettingsConfig(settings SettingsConfig) SettingsConfig {
	settings.Schedules.Fingerprint.Protocols = slices.Clone(settings.Schedules.Fingerprint.Protocols)
	settings.ContentSafety = cloneContentSafetyConfig(settings.ContentSafety)
	// 提示词条目含大段文本，按值拷贝 slice 会被共享修改污染，必须逐条复制。
	settings.Prompts.Entries = slices.Clone(settings.Prompts.Entries)
	settings.Disguise.IdentityPatterns = slices.Clone(settings.Disguise.IdentityPatterns)
	return settings
}

func cloneContentSafetyConfig(settings ContentSafetyConfig) ContentSafetyConfig {
	settings.SensitiveWord.CustomWords = slices.Clone(settings.SensitiveWord.CustomWords)
	settings.SensitiveInfo.EnabledRules = slices.Clone(settings.SensitiveInfo.EnabledRules)
	settings.Credential.EnabledRules = slices.Clone(settings.Credential.EnabledRules)
	settings.DangerousCmd.EnabledRules = slices.Clone(settings.DangerousCmd.EnabledRules)
	settings.Whitelist.ToolNames = slices.Clone(settings.Whitelist.ToolNames)
	settings.Allowlist.Entries = slices.Clone(settings.Allowlist.Entries)
	settings.Allowlist.Patterns = slices.Clone(settings.Allowlist.Patterns)
	settings.CustomRules.Rules = slices.Clone(settings.CustomRules.Rules)
	return settings
}
