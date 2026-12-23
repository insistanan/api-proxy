package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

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

// CommandReviewSnapshot 只包含命令闸门使用的同一版本配置。
type CommandReviewSnapshot struct {
	SafetyEnabled bool
	Command       DangerousCmdConfig
	AI            GlobalAISettings
}

func (cm *ConfigManager) GetCommandReviewSnapshot() CommandReviewSnapshot {
	settings := &cm.readSnapshot().config.Settings
	command := settings.ContentSafety.DangerousCmd
	command.EnabledRules = slices.Clone(command.EnabledRules)
	return CommandReviewSnapshot{SafetyEnabled: settings.ContentSafety.Enabled, Command: command, AI: settings.AI}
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

// ValidateContentSafetyConfig 校验内容安全规则选择，拒绝未知、空白或重复配置。
func ValidateContentSafetyConfig(settings ContentSafetyConfig) error {
	switch protocol := settings.DangerousCmd.AIGate.Protocol; protocol {
	case "", "chat", "decisions":
	default:
		return proxyConfigErrorf("危险命令审批协议无效: %q", protocol)
	}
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
