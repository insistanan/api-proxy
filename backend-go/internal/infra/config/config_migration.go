package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"slices"
	"strings"
)

const currentConfigSchema = 1

// 仅无版本文件允许一对一模型映射；保留其余原始字段供严格解码报错。
func migrateLegacyModelMappings(data []byte) ([]byte, error) {
	var root map[string]json.RawMessage
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	changed := false
	for _, name := range []string{"upstream", "responsesUpstream", "geminiUpstream", "chatUpstream", "imagesUpstream", "embeddingsUpstream", "decisionsUpstream"} {
		raw, exists := root[name]
		if !exists {
			continue
		}
		var channels []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &channels); err != nil {
			return nil, err
		}
		listChanged := false
		for _, channel := range channels {
			raw, exists := channel["modelMapping"]
			if !exists {
				continue
			}
			var mapping map[string]json.RawMessage
			if err := json.Unmarshal(raw, &mapping); err != nil {
				return nil, err
			}
			mappingChanged := false
			for source, target := range mapping {
				if bytes.HasPrefix(bytes.TrimSpace(target), []byte(`"`)) {
					mapping[source] = append(append([]byte{'['}, target...), ']')
					mappingChanged = true
				}
			}
			if mappingChanged {
				encoded, err := json.Marshal(mapping)
				if err != nil {
					return nil, err
				}
				channel["modelMapping"] = encoded
				listChanged = true
			}
		}
		if listChanged {
			encoded, err := json.Marshal(channels)
			if err != nil {
				return nil, err
			}
			root[name], changed = encoded, true
		}
	}
	if !changed {
		return data, nil
	}
	return json.Marshal(root)
}

// 仅在读取配置文件时接收已退役字段，沿用 encoding/json 的字段名匹配和严格校验。
func decodeStoredConfig(data []byte, candidate *Config) (bool, error) {
	var stored struct {
		*Config
		IntentRouting             json.RawMessage `json:"intentRouting"`
		ClaudeCodeDisguiseEnabled *bool           `json:"claudeCodeDisguiseEnabled"`
		CodexDisguiseEnabled      *bool           `json:"codexDisguiseEnabled"`
		Settings                  struct {
			*SettingsConfig
			ContentSafety struct {
				*ContentSafetyConfig
				Credential struct {
					*CredentialConfig
					UserInputMode    json.RawMessage `json:"userInputMode"`
					ToolResultMode   json.RawMessage `json:"toolResultMode"`
					ToolArgumentMode json.RawMessage `json:"toolArgumentMode"`
				} `json:"credential"`
				DangerousCmd struct {
					*DangerousCmdConfig
					Semantic json.RawMessage `json:"semantic"`
				} `json:"dangerousCmd"`
			} `json:"contentSafety"`
			// 旧版日志策略：保留期拆成三项，并带日志路径与指标持久化开关；现已收敛。
			Gateway struct {
				*GatewaySettings
				LogRuntimeRetentionDays   *int    `json:"logRuntimeRetentionDays"`
				LogCallRetentionDays      *int    `json:"logCallRetentionDays"`
				LogBodyRetentionDays      *int    `json:"logBodyRetentionDays"`
				MetricsPersistenceEnabled *bool   `json:"metricsPersistenceEnabled"`
				LogDBPath                 *string `json:"logDBPath"`
			} `json:"gateway"`
			// 旧版 Skills 远端仓库地址；Git 同步能力退休后仅保留目录设置。
			Extensions struct {
				*ExtensionsSettings
				SkillsRepoURL json.RawMessage `json:"skillsRepoUrl"`
			} `json:"extensions"`
		} `json:"settings"`
	}
	stored.Config = candidate
	stored.Settings.SettingsConfig = &candidate.Settings
	stored.Settings.Gateway.GatewaySettings = &candidate.Settings.Gateway
	stored.Settings.Extensions.ExtensionsSettings = &candidate.Settings.Extensions
	safety := &stored.Settings.ContentSafety
	safety.ContentSafetyConfig = &candidate.Settings.ContentSafety
	safety.Credential.CredentialConfig = &candidate.Settings.ContentSafety.Credential
	safety.DangerousCmd.DangerousCmdConfig = &candidate.Settings.ContentSafety.DangerousCmd
	if err := decodeStrictConfigJSON(data, &stored); err != nil {
		return false, err
	}
	legacyCredentialModes := false
	for _, mode := range []struct {
		name string
		raw  json.RawMessage
	}{
		{"userInputMode", safety.Credential.UserInputMode},
		{"toolResultMode", safety.Credential.ToolResultMode},
		{"toolArgumentMode", safety.Credential.ToolArgumentMode},
	} {
		if len(mode.raw) == 0 {
			continue
		}
		legacyCredentialModes = true
		var value string
		if err := json.Unmarshal(mode.raw, &value); err != nil {
			return false, fmt.Errorf("credential.%s 必须是字符串: %w", mode.name, err)
		}
		if value != ContentSafetyModeAudit && value != ContentSafetyModeBlock && value != ContentSafetyModeMask {
			return false, fmt.Errorf("credential.%s 的值无效: %q", mode.name, value)
		}
		if mode.name == "userInputMode" && value == ContentSafetyModeMask {
			candidate.Settings.ContentSafety.SensitiveData.Mode = ContentSafetyModeMask
		}
	}
	candidate.legacyClaudeCodeDisguiseEnabled = stored.ClaudeCodeDisguiseEnabled != nil && *stored.ClaudeCodeDisguiseEnabled
	candidate.legacyCodexDisguiseEnabled = stored.CodexDisguiseEnabled != nil && *stored.CodexDisguiseEnabled
	candidate.legacyDisguiseFieldsPresent = stored.ClaudeCodeDisguiseEnabled != nil || stored.CodexDisguiseEnabled != nil
	return legacyCredentialModes || stored.IntentRouting != nil || safety.DangerousCmd.Semantic != nil ||
		stored.Settings.Gateway.LogRuntimeRetentionDays != nil ||
		stored.Settings.Gateway.LogCallRetentionDays != nil ||
		stored.Settings.Gateway.LogBodyRetentionDays != nil ||
		stored.Settings.Gateway.MetricsPersistenceEnabled != nil ||
		stored.Settings.Gateway.LogDBPath != nil ||
		stored.Settings.Extensions.SkillsRepoURL != nil, nil
}

// prepareCandidate 在临时候选中完成解码、默认值/旧格式迁移、归一化与
// 校验（R3：读者只能拿到完整旧快照或完整新快照，不存在边改边检查）。
// 返回 (候选配置, 是否需要回写, 错误)。错误时候选不发布。
func (cm *ConfigManager) prepareCandidate(data []byte) (Config, bool, error) {
	candidate, needMain, _, err := cm.prepareCandidateCore(data, nil, false, true)
	return candidate, needMain, err
}

func (cm *ConfigManager) prepareCandidateWithSplit(
	mainData []byte,
	splitFiles map[string][]byte,
	allowRelativeSkillsDir bool,
) (Config, bool, map[string]bool, error) {
	return cm.prepareCandidateCore(mainData, splitFiles, true, allowRelativeSkillsDir)
}

func (cm *ConfigManager) prepareCandidateCore(
	data []byte,
	splitFiles map[string][]byte,
	hasSplit bool,
	allowRelativeSkillsDir bool,
) (Config, bool, map[string]bool, error) {
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return Config{}, false, nil, proxyConfigErrorf("配置根节点必须是 JSON 对象")
	}
	var candidate Config
	var version struct {
		SchemaVersion int `json:"schemaVersion"`
	}
	if err := json.Unmarshal(data, &version); err != nil {
		return Config{}, false, nil, fmt.Errorf("读取配置版本失败: %w", err)
	}
	if version.SchemaVersion == 0 {
		var err error
		data, err = migrateLegacyModelMappings(data)
		if err != nil {
			return Config{}, false, nil, fmt.Errorf("迁移旧模型映射失败: %w", err)
		}
	}
	// 早期带版本的配置会省略空范围。显式写入的空字符串仍保留为关闭时的草稿。
	candidate.Settings.ContentSafety.SensitiveInfo.IPMaskScope = SensitiveInfoIPMaskScopePublic
	retiredSettings, err := decodeStoredConfig(data, &candidate)
	if err != nil {
		return Config{}, false, nil, fmt.Errorf("配置 JSON 解析失败: %w", err)
	}
	if candidate.SchemaVersion < 0 || candidate.SchemaVersion > currentConfigSchema {
		return Config{}, false, nil, proxyConfigErrorf("不支持的配置 schemaVersion: %d", candidate.SchemaVersion)
	}
	if err := validateProtocolFlags(&candidate); err != nil {
		return Config{}, false, nil, err
	}
	if err := materializeFreeChannels(&candidate); err != nil {
		return Config{}, false, nil, err
	}

	needSaveDefaults, err := applyConfigDefaultsTo(&candidate, data)
	if err != nil {
		return Config{}, false, nil, err
	}
	needManagedMigration, err := migrateManagedSettings(&candidate, data)
	if err != nil {
		return Config{}, false, nil, fmt.Errorf("迁移全局设置失败: %w", err)
	}
	needMigration := candidate.SchemaVersion == 0
	if needMigration {
		migrateOldFormatIn(&candidate)
		candidate.CurrentUpstream, candidate.CurrentResponsesUpstream = 0, 0
	}
	if clearRuntimePromotions(&candidate) {
		needMigration = true
	}
	needNormalization := normalizeChannelListsIn(&candidate)
	if normalizeClientDisguiseIn(&candidate) {
		needNormalization = true
	}
	// 旧相对路径只在读取边界转换一次，保存与运行时统一使用规范值。
	if _, hasSplitExt := splitFiles[splitFileExtensions]; !hasSplit || !hasSplitExt {
		if path := candidate.Settings.Extensions.SkillsDir; path != "" && !filepath.IsAbs(path) {
			if !allowRelativeSkillsDir {
				return Config{}, false, nil, proxyConfigErrorf("extensions.skillsDir 必须是当前系统的绝对路径或留空")
			}
			resolved, err := ResolveSkillsDir(path)
			if err != nil {
				return Config{}, false, nil, err
			}
			candidate.Settings.Extensions.SkillsDir = resolved
			needNormalization = true
		}
	}
	var legacyMainPresent bool
	var splitNeedSave map[string]bool
	if hasSplit {
		legacyMainPresent, splitNeedSave, err = applySplitFilesToCandidate(&candidate, splitFiles, data, allowRelativeSkillsDir)
		if err != nil {
			return Config{}, false, nil, err
		}
	}
	candidate.SchemaVersion = currentConfigSchema
	beforeValidation, err := json.Marshal(candidate)
	if err != nil {
		return Config{}, false, nil, fmt.Errorf("编码规范化前配置失败: %w", err)
	}
	if err := validateConfig(&candidate); err != nil {
		return Config{}, false, nil, err
	}
	afterValidation, err := json.Marshal(candidate)
	if err != nil {
		return Config{}, false, nil, fmt.Errorf("编码规范化后配置失败: %w", err)
	}
	needNormalization = needNormalization || !bytes.Equal(beforeValidation, afterValidation)

	// 自检：没有配置 key 的渠道自动暂停
	needKeyCheck := validateChannelKeysIn(&candidate)

	needSaveMain := retiredSettings || needSaveDefaults || needManagedMigration || needMigration || needNormalization || needKeyCheck || legacyMainPresent
	return candidate, needSaveMain, splitNeedSave, nil
}

// applyConfigDefaultsTo 应用配置默认值到候选（在候选上进行，不触碰当前快照）。
// rawJSON: 原始 JSON 数据，用于检测字段是否存在
// 返回是否需要保存迁移结果；格式或分组校验失败时不发布候选。
func applyConfigDefaultsTo(candidate *Config, rawJSON []byte) (bool, error) {
	needSave := false

	// 七组渠道都按配置顺序故障转移，统一迁移历史上的其他模式。
	for _, set := range candidate.channelSets() {
		if *set.loadBalance == "" || (candidate.SchemaVersion == 0 && *set.loadBalance != "failover") {
			*set.loadBalance = "failover"
			needSave = true
		}
	}

	// 只解码需要区分“缺失”和“零值”的字段，避免逐层重复解析同一份配置。
	var fields struct {
		FuzzyModeEnabled      json.RawMessage              `json:"fuzzyModeEnabled"`
		CircuitBreakerEnabled json.RawMessage              `json:"circuitBreakerEnabled"`
		Insights              json.RawMessage              `json:"insights"`
		OfficialSkills        json.RawMessage              `json:"officialSkills"`
		Upstream              []map[string]json.RawMessage `json:"upstream"`
		ResponsesUpstream     []map[string]json.RawMessage `json:"responsesUpstream"`
		GeminiUpstream        []map[string]json.RawMessage `json:"geminiUpstream"`
		ChatUpstream          []map[string]json.RawMessage `json:"chatUpstream"`
		Settings              struct {
			AI            json.RawMessage            `json:"ai"`
			Schedules     json.RawMessage            `json:"schedules"`
			ContentSafety json.RawMessage            `json:"contentSafety"`
			Network       map[string]json.RawMessage `json:"network"`
		} `json:"settings"`
	}
	if err := json.Unmarshal(rawJSON, &fields); err != nil {
		return false, fmt.Errorf("解析配置迁移字段失败: %w", err)
	}
	if len(fields.FuzzyModeEnabled) == 0 {
		candidate.FuzzyModeEnabled = true
		needSave = true
	}
	if len(fields.Settings.AI) == 0 {
		candidate.Settings.AI = DefaultGlobalAISettings()
		needSave = true
	} else {
		candidate.Settings.AI = NormalizeGlobalAISettings(candidate.Settings.AI)
	}
	if len(fields.CircuitBreakerEnabled) == 0 {
		candidate.CircuitBreakerEnabled = true
		needSave = true
	}
	if len(fields.Insights) > 0 {
		insightsChanged, err := applyInsightsDefaults(&candidate.Insights, fields.Insights)
		if err != nil {
			return false, err
		}
		needSave = needSave || insightsChanged
	} else {
		candidate.Insights = DefaultInsightsSettings()
	}
	if len(fields.OfficialSkills) > 0 {
		officialChanged, err := applyOfficialSkillsDefaults(&candidate.OfficialSkills, fields.OfficialSkills)
		if err != nil {
			return false, err
		}
		needSave = needSave || officialChanged
	} else {
		candidate.OfficialSkills = DefaultOfficialSkillsSettings()
	}
	schedulesChanged, err := applyScheduleDefaults(candidate, fields.Settings.Schedules)
	if err != nil {
		return false, err
	}
	needSave = needSave || schedulesChanged
	for _, group := range []struct {
		upstreams []UpstreamConfig
		fields    []map[string]json.RawMessage
	}{
		{candidate.Upstream, fields.Upstream},
		{candidate.ResponsesUpstream, fields.ResponsesUpstream},
		{candidate.GeminiUpstream, fields.GeminiUpstream},
		{candidate.ChatUpstream, fields.ChatUpstream},
	} {
		for index := range group.upstreams {
			if index >= len(group.fields) {
				break
			}
			upstream := &group.upstreams[index]
			// 墓碑只保存身份字段，不能为其补入每次序列化都会丢弃的能力默认值。
			if GetChannelStatus(upstream) == ChannelStatusDeleted {
				continue
			}
			_, capabilityConfigured := group.fields[index]["visionCapable"]
			_, layerConfigured := group.fields[index]["visionLayerEnabled"]
			if !capabilityConfigured && !layerConfigured {
				upstream.VisionCapable = true
				upstream.VisionLayerEnabled = false
				upstream.VisionLayerChannelID = ""
				upstream.VisionLayerModel = ""
				needSave = true
			}
		}
	}
	if len(fields.Settings.ContentSafety) == 0 {
		candidate.Settings.ContentSafety = DefaultContentSafetyConfig()
		needSave = true
	} else if candidate.SchemaVersion == 0 && migrateContentSafetyConfig(&candidate.Settings.ContentSafety, fields.Settings.ContentSafety) {
		needSave = true
	}
	// 旧版代理地址非空即生效，仅在缺少开关时保持这个行为。
	if _, hasEnabled := fields.Settings.Network["upstreamProxyEnabled"]; candidate.SchemaVersion == 0 && !hasEnabled &&
		strings.TrimSpace(candidate.Settings.Network.UpstreamProxyURL) != "" {
		candidate.Settings.Network.UpstreamProxyEnabled = true
		needSave = true
	}

	for _, set := range candidate.channelSets() {
		normalized, changed, err := ensurePoolsAndAssignments(*set.pools, *set.upstreams)
		if err != nil {
			return false, fmt.Errorf("%s 分组配置无效: %w", set.name, err)
		}
		*set.pools = normalized
		needSave = needSave || changed
	}

	return needSave, nil
}

func migrateContentSafetyConfig(settings *ContentSafetyConfig, rawJSON []byte) bool {
	if settings == nil {
		return false
	}
	defaults := DefaultContentSafetyConfig()
	if isNullJSON(rawJSON) {
		*settings = defaults
		return true
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rawJSON, &raw); err != nil {
		return false
	}
	changed := false
	if rawSensitiveData, exists := raw["sensitiveData"]; !exists {
		settings.SensitiveData = defaults.SensitiveData
		changed = true
	} else {
		var fields map[string]json.RawMessage
		if json.Unmarshal(rawSensitiveData, &fields) == nil {
			if _, exists := fields["mode"]; !exists || strings.TrimSpace(settings.SensitiveData.Mode) == "" {
				settings.SensitiveData = defaults.SensitiveData
				changed = true
			}
		}
	}
	if _, exists := raw["sensitiveWord"]; !exists {
		settings.SensitiveWord = defaults.SensitiveWord
		changed = true
	}
	if rawInfo, exists := raw["sensitiveInfo"]; !exists {
		settings.SensitiveInfo = defaults.SensitiveInfo
		changed = true
	} else {
		var fields map[string]json.RawMessage
		if json.Unmarshal(rawInfo, &fields) == nil {
			if _, exists := fields["mode"]; !exists || strings.TrimSpace(settings.SensitiveInfo.Mode) == "" {
				settings.SensitiveInfo.Mode = defaults.SensitiveInfo.Mode
				changed = true
			}
			if _, exists := fields["ipMaskScope"]; !exists || strings.TrimSpace(settings.SensitiveInfo.IPMaskScope) == "" {
				settings.SensitiveInfo.IPMaskScope = defaults.SensitiveInfo.IPMaskScope
				changed = true
			}
		}
	}

	_, credentialExists := raw["credential"]
	if !credentialExists {
		settings.Credential = defaults.Credential
		changed = true
	} else {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw["credential"], &fields) == nil {
			// 旧模式字段由 decodeStoredConfig 消耗；这里仅据 userInputMode=mask
			// 还原旧版 API Key 的可逆脱敏语义。
			if mode, ok := fields["userInputMode"]; ok {
				var value string
				if json.Unmarshal(mode, &value) == nil && strings.TrimSpace(value) == ContentSafetyModeMask &&
					settings.SensitiveData.Mode != ContentSafetyModeMask {
					settings.SensitiveData.Mode = ContentSafetyModeMask
					changed = true
				}
			}
		}
	}

	legacyAPIKey := false
	legacySensitiveInfoEnabled := settings.SensitiveInfo.Enabled
	filteredInfoRules := make([]string, 0, len(settings.SensitiveInfo.EnabledRules))
	for _, rule := range settings.SensitiveInfo.EnabledRules {
		if rule == CredentialRuleAPIKey {
			legacyAPIKey = true
			changed = true
			continue
		}
		filteredInfoRules = append(filteredInfoRules, rule)
	}
	settings.SensitiveInfo.EnabledRules = filteredInfoRules
	if legacyAPIKey && len(filteredInfoRules) == 0 && settings.SensitiveInfo.Enabled {
		settings.SensitiveInfo.Enabled = false
		changed = true
	}
	if legacyAPIKey && !slices.Contains(settings.Credential.EnabledRules, CredentialRuleAPIKey) {
		settings.Credential.EnabledRules = append(settings.Credential.EnabledRules, CredentialRuleAPIKey)
		if !credentialExists {
			settings.Credential.Enabled = legacySensitiveInfoEnabled
			settings.SensitiveData.Mode = ContentSafetyModeMask
		}
	}

	if _, exists := raw["dangerousCmd"]; !exists {
		settings.DangerousCmd = defaults.DangerousCmd
		changed = true
	}
	// 旧配置的 dangerousCmd 没有 aiGate 子对象（Go 零值 WaitSeconds=0）：
	// 补默认等待秒数，保持"未启用但参数就绪"的形态。
	if settings.DangerousCmd.AIGate.WaitSeconds == 0 {
		settings.DangerousCmd.AIGate.WaitSeconds = defaults.DangerousCmd.AIGate.WaitSeconds
		changed = true
	}
	if settings.SensitiveWord.CustomWords == nil {
		settings.SensitiveWord.CustomWords = []string{}
		changed = true
	}
	if settings.SensitiveInfo.EnabledRules == nil {
		settings.SensitiveInfo.EnabledRules = []string{}
		changed = true
	}
	if settings.Credential.EnabledRules == nil {
		settings.Credential.EnabledRules = []string{}
		changed = true
	}
	if settings.DangerousCmd.EnabledRules == nil {
		settings.DangerousCmd.EnabledRules = []string{}
		changed = true
	}
	return changed
}

func isNullJSON(raw []byte) bool {
	return strings.TrimSpace(string(raw)) == "null"
}

// migrateOldFormatIn 在候选上迁移旧格式配置，返回是否有迁移。
func migrateOldFormatIn(candidate *Config) bool {
	changed := false
	for _, set := range candidate.channelSets() {
		current := 0
		switch set.kind {
		case "messages":
			current = candidate.CurrentUpstream
		case "responses":
			current = candidate.CurrentResponsesUpstream
		}
		changed = migrateUpstreamsList(*set.upstreams, current) || changed
	}
	return changed
}

func normalizeChannelListsIn(candidate *Config) bool {
	changed := false
	lists := upstreamLists(candidate)
	for _, upstreams := range lists {
		if candidate.SchemaVersion == 0 {
			changed = ensureUpstreamIDs(upstreams) || changed
		}
		changed = normalizeUpstreamPriorities(upstreams) || changed
	}
	return changed
}

// 配置属于封闭契约；拒绝未知字段，避免拼写错误在下一次保存时静默消失。
func decodeStrictConfigJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("配置必须且只能包含一个 JSON 对象")
	}
	return nil
}

// normalizeClientDisguiseIn 把旧版两个布尔开关迁移为按协议的单一身份配置。
// 已存在的 ClientDisguiseByProtocol 只补齐缺失协议，不覆盖用户显式选择。
func normalizeClientDisguiseIn(candidate *Config) bool {
	changed := candidate.legacyDisguiseFieldsPresent
	if candidate.ClientDisguiseByProtocol == nil {
		candidate.ClientDisguiseByProtocol = make(map[string]string, len(ClientDisguiseProtocols))
		changed = true
	}
	defaults := map[string]string{
		"messages":  ClientDisguiseOff,
		"responses": ClientDisguiseOff,
		"chat":      ClientDisguiseOff,
	}
	if candidate.legacyClaudeCodeDisguiseEnabled {
		defaults["messages"] = ClientDisguiseClaudeCode
	}
	if candidate.legacyCodexDisguiseEnabled {
		defaults["responses"] = ClientDisguiseCodex
	}
	for _, protocol := range ClientDisguiseProtocols {
		// Gemini 入口固定伪装为 Antigravity CLI，不接受关闭或其它身份。
		if protocol == "gemini" {
			if candidate.ClientDisguiseByProtocol[protocol] != ClientDisguiseAntigravity {
				candidate.ClientDisguiseByProtocol[protocol] = ClientDisguiseAntigravity
				changed = true
			}
			continue
		}
		current := strings.TrimSpace(candidate.ClientDisguiseByProtocol[protocol])
		if IsClientDisguiseIdentity(current) {
			continue
		}
		candidate.ClientDisguiseByProtocol[protocol] = defaults[protocol]
		changed = true
	}
	candidate.legacyClaudeCodeDisguiseEnabled = false
	candidate.legacyCodexDisguiseEnabled = false
	candidate.legacyDisguiseFieldsPresent = false
	return changed
}

// migrateUpstreamsList 迁移单个渠道列表
func migrateUpstreamsList(upstreams []UpstreamConfig, currentIdx int) bool {
	if len(upstreams) == 0 {
		return false
	}

	// 检查是否已有 status 字段
	for _, up := range upstreams {
		if up.Status != "" {
			return false
		}
	}

	// 需要迁移
	if currentIdx < 0 || currentIdx >= len(upstreams) {
		currentIdx = 0
	}

	for i := range upstreams {
		if i == currentIdx {
			upstreams[i].Status = "active"
		} else {
			upstreams[i].Status = "disabled"
		}
	}

	return true
}

// validateChannelKeysIn 在候选上自检渠道密钥配置：
// 没有配置 API key 的渠道，即使状态为 active 也应暂停。
// 返回 true 表示有配置被修改，需要保存。
func validateChannelKeysIn(candidate *Config) bool {
	changed := false
	for _, set := range candidate.channelSets() {
		changed = validateUpstreamKeys(*set.upstreams, set.name) || changed
	}
	return changed
}

func validateUpstreamKeys(upstreams []UpstreamConfig, label string) bool {
	changed := false
	for index := range upstreams {
		upstream := &upstreams[index]
		if upstream.Status == ChannelStatusActive && len(upstream.APIKeys) == 0 {
			upstream.Status = ChannelStatusSuspended
			changed = true
			log.Printf("[Config-Validate] 警告: %s 渠道 [%d] %s 没有配置 API key，已自动暂停", label, index, upstream.Name)
		}
	}
	return changed
}
