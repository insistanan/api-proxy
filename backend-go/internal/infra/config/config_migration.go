package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strings"
)

const currentConfigSchema = 1

// 版本可能写在渠道之后，先读完整根对象，再按版本解码渠道。退役选项不进入运行时结构。
func decodeStoredChannel(raw json.RawMessage, dst *UpstreamConfig, kind string, version int) (bool, error) {
	input := struct {
		upstreamInput
		Compaction         json.RawMessage `json:"compaction"`
		HTTPVersion        json.RawMessage `json:"httpVersion"`
		ModelMapping       json.RawMessage `json:"modelMapping"`
		VisionCapable      *bool           `json:"visionCapable"`
		VisionLayerEnabled *bool           `json:"visionLayerEnabled"`
	}{upstreamInput: newUpstreamInput()}
	if err := decodeStrictConfigJSON(raw, &input); err != nil {
		return false, err
	}
	if err := input.apply(dst); err != nil {
		return false, err
	}
	if input.ModelMapping != nil {
		if version == 0 {
			mapping, err := migrateModelMapping(input.ModelMapping)
			if err != nil {
				return false, err
			}
			dst.ModelMapping = mapping
		} else if err := json.Unmarshal(input.ModelMapping, &dst.ModelMapping); err != nil {
			return false, fmt.Errorf("modelMapping: %w", err)
		}
	}
	changed := input.Compaction != nil || input.HTTPVersion != nil
	if input.VisionCapable != nil {
		dst.VisionCapable = *input.VisionCapable
	}
	if input.VisionLayerEnabled != nil {
		dst.VisionLayerEnabled = *input.VisionLayerEnabled
	}
	if dst.BuiltinProvider != "" {
		return changed, nil
	}
	if dst.Status == ChannelStatusDeleted {
		// 删除占位不保存并发上限；只在仍含运行配置时清理回写。
		dst.MaxConcurrency, dst.MaxBranchConcurrency = 0, 0
		placeholder := deletedChannel(dst)
		changed = changed || !reflect.DeepEqual(*dst, placeholder)
		*dst = placeholder
		return changed, nil
	}
	if input.VisionCapable == nil && input.VisionLayerEnabled == nil && IsConversationChannelKind(kind) {
		dst.VisionCapable = true
		changed = true
	}
	return changed, nil
}

func migrateModelMapping(raw json.RawMessage) (map[string][]string, error) {
	var sources map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sources); err != nil {
		return nil, err
	}
	mapping := make(map[string][]string, len(sources))
	for source, target := range sources {
		var models []string
		if target[0] == '"' {
			models = make([]string, 1)
			if err := json.Unmarshal(target, &models[0]); err != nil {
				return nil, err
			}
		} else if err := json.Unmarshal(target, &models); err != nil {
			return nil, fmt.Errorf("modelMapping.%s: %w", source, err)
		}
		mapping[source] = models
	}
	return mapping, nil
}

// 仅在读取配置文件时接收已退役字段，沿用 encoding/json 的字段名匹配和严格校验。
func decodeStoredConfig(data []byte, candidate *Config) (bool, error) {
	var stored struct {
		*Config
		FuzzyModeEnabled          *bool             `json:"fuzzyModeEnabled"`
		CircuitBreakerEnabled     *bool             `json:"circuitBreakerEnabled"`
		Insights                  json.RawMessage   `json:"insights"`
		OfficialSkills            json.RawMessage   `json:"officialSkills"`
		Upstream                  []json.RawMessage `json:"upstream"`
		ResponsesUpstream         []json.RawMessage `json:"responsesUpstream"`
		GeminiUpstream            []json.RawMessage `json:"geminiUpstream"`
		ChatUpstream              []json.RawMessage `json:"chatUpstream"`
		ImagesUpstream            []json.RawMessage `json:"imagesUpstream"`
		EmbeddingsUpstream        []json.RawMessage `json:"embeddingsUpstream"`
		DecisionsUpstream         []json.RawMessage `json:"decisionsUpstream"`
		CurrentUpstream           *int              `json:"currentUpstream"`
		CurrentResponsesUpstream  *int              `json:"currentResponsesUpstream"`
		IntentRouting             json.RawMessage   `json:"intentRouting"`
		AllowlistCommitID         json.RawMessage   `json:"allowlistCommitId"`
		ClaudeCodeDisguiseEnabled *bool             `json:"claudeCodeDisguiseEnabled"`
		CodexDisguiseEnabled      *bool             `json:"codexDisguiseEnabled"`
		Settings                  struct {
			Schedules     ScheduleSettings  `json:"schedules"`
			AI            *GlobalAISettings `json:"ai"`
			Gateway       json.RawMessage   `json:"gateway"`
			Disguise      json.RawMessage   `json:"disguise"`
			ContentSafety json.RawMessage   `json:"contentSafety"`
			Network       struct {
				*NetworkSettings
				Enabled *bool `json:"upstreamProxyEnabled"`
			} `json:"network"`
			Prompts    *PromptSettings `json:"prompts"`
			Extensions *struct {
				ExtensionsSettings
				SkillsRepoURL json.RawMessage `json:"skillsRepoUrl"`
			} `json:"extensions"`
		} `json:"settings"`
	}
	stored.Config = candidate
	settings := &stored.Settings
	settings.Network.NetworkSettings = &candidate.Settings.Network
	settings.Schedules = DefaultScheduleSettings()
	if err := decodeStrictConfigJSON(data, &stored); err != nil {
		return false, err
	}
	candidate.Settings.Schedules = settings.Schedules
	if candidate.SchemaVersion < 0 || candidate.SchemaVersion > currentConfigSchema {
		return false, proxyConfigErrorf("不支持的配置 schemaVersion: %d", candidate.SchemaVersion)
	}
	groups := map[string][]json.RawMessage{
		"messages": stored.Upstream, "responses": stored.ResponsesUpstream,
		"gemini": stored.GeminiUpstream, "chat": stored.ChatUpstream, "images": stored.ImagesUpstream,
		"embeddings": stored.EmbeddingsUpstream, "decisions": stored.DecisionsUpstream,
	}
	channelsChanged := false
	for _, set := range candidate.channelSets() {
		entries := groups[set.kind]
		if entries == nil {
			continue
		}
		channels := make([]UpstreamConfig, len(entries))
		for i, raw := range entries {
			changed, err := decodeStoredChannel(raw, &channels[i], set.kind, candidate.SchemaVersion)
			if err != nil {
				return false, fmt.Errorf("%s 渠道 [%d]: %w", set.name, i, err)
			}
			channelsChanged = channelsChanged || changed
		}
		*set.upstreams = channels
	}
	candidate.Insights = DefaultInsightsSettings()
	if stored.Insights != nil {
		if err := candidate.Insights.UnmarshalJSON(stored.Insights); err != nil {
			return false, fmt.Errorf("解析 insights 失败: %w", err)
		}
	}
	candidate.OfficialSkills = DefaultOfficialSkillsSettings()
	if stored.OfficialSkills != nil {
		if err := candidate.OfficialSkills.UnmarshalJSON(stored.OfficialSkills); err != nil {
			return false, fmt.Errorf("解析 officialSkills 失败: %w", err)
		}
	}
	if settings.Prompts != nil {
		candidate.Settings.Prompts = *settings.Prompts
	}
	if settings.Extensions != nil {
		candidate.Settings.Extensions = settings.Extensions.ExtensionsSettings
	}
	inline := stored.Insights != nil || stored.OfficialSkills != nil || settings.Prompts != nil || settings.Extensions != nil
	candidate.FuzzyModeEnabled = stored.FuzzyModeEnabled == nil || *stored.FuzzyModeEnabled
	candidate.CircuitBreakerEnabled = stored.CircuitBreakerEnabled == nil || *stored.CircuitBreakerEnabled
	candidate.Settings.AI = DefaultGlobalAISettings()
	assignWhenSet(&candidate.Settings.AI, settings.AI)
	defaults := stored.FuzzyModeEnabled == nil || stored.CircuitBreakerEnabled == nil || settings.AI == nil
	network := &candidate.Settings.Network
	// 旧版代理地址非空即生效，仅在缺少开关时保持这个行为。
	network.UpstreamProxyEnabled = candidate.SchemaVersion == 0 && strings.TrimSpace(network.UpstreamProxyURL) != ""
	assignWhenSet(&network.UpstreamProxyEnabled, settings.Network.Enabled)
	managed, err := migrateManagedSettings(candidate, settings.Gateway, settings.Disguise)
	if err != nil {
		return false, fmt.Errorf("迁移全局设置失败: %w", err)
	}
	safety, err := decodeStoredSafety(settings.ContentSafety, candidate)
	if err != nil {
		return false, fmt.Errorf("解析内容安全设置失败: %w", err)
	}
	selected := map[string]int{}
	if stored.CurrentUpstream != nil {
		selected["messages"] = *stored.CurrentUpstream
	}
	if stored.CurrentResponsesUpstream != nil {
		selected["responses"] = *stored.CurrentResponsesUpstream
	}
	if candidate.SchemaVersion == 0 {
		migrateChannelStatus(candidate, selected)
	} else if selected["messages"] != 0 || selected["responses"] != 0 {
		return false, proxyConfigErrorf("currentUpstream/currentResponsesUpstream 已退役，请使用渠道 status")
	} else if len(selected) != 0 {
		channelsChanged = true
	}
	disguiseChanged := migrateClientDisguise(candidate, stored.ClaudeCodeDisguiseEnabled, stored.CodexDisguiseEnabled)
	return channelsChanged || disguiseChanged || inline || defaults || managed || safety || stored.IntentRouting != nil || stored.AllowlistCommitID != nil, nil
}

// 启动、重载与导入共用同一读取边界。单文件配置等同于没有附带拆分文件。
func prepareCandidate(
	data []byte,
	splitFiles map[string][]byte,
	allowRelativeSkillsDir bool,
) (Config, bool, map[string]bool, error) {
	var candidate Config
	migrated, err := decodeStoredConfig(data, &candidate)
	if err != nil {
		return Config{}, false, nil, fmt.Errorf("配置 JSON 解析失败: %w", err)
	}
	defaultsChanged, err := applyPoolDefaults(&candidate)
	if err != nil {
		return Config{}, false, nil, err
	}
	freeChanged, err := materializeFreeChannels(&candidate)
	if err != nil {
		return Config{}, false, nil, err
	}
	needSaveMain := candidate.SchemaVersion == 0 || migrated || defaultsChanged || freeChanged
	needSaveMain = stripRuntimeChannelFields(&candidate, false) || needSaveMain
	needSaveMain = normalizeChannelListsIn(&candidate) || needSaveMain
	splitNeedSave, err := applySplitFilesToCandidate(&candidate, splitFiles, allowRelativeSkillsDir)
	if err != nil {
		return Config{}, false, nil, err
	}
	candidate.SchemaVersion = currentConfigSchema
	normalized, err := normalizeAndValidateConfig(&candidate)
	if err != nil {
		return Config{}, false, nil, err
	}
	return candidate, needSaveMain || normalized, splitNeedSave, nil
}

func decodeStoredSafety(raw json.RawMessage, candidate *Config) (bool, error) {
	safety := &candidate.Settings.ContentSafety
	if raw == nil || (candidate.SchemaVersion == 0 && isNullJSON(raw)) {
		*safety = DefaultContentSafetyConfig()
		return true, nil
	}
	var input struct {
		*ContentSafetyConfig
		Credential *struct {
			CredentialConfig
			UserInputMode    json.RawMessage `json:"userInputMode"`
			ToolResultMode   json.RawMessage `json:"toolResultMode"`
			ToolArgumentMode json.RawMessage `json:"toolArgumentMode"`
		} `json:"credential"`
		DangerousCmd struct {
			*DangerousCmdConfig
			Semantic json.RawMessage `json:"semantic"`
		} `json:"dangerousCmd"`
	}
	safety.SensitiveInfo.IPMaskScope = SensitiveInfoIPMaskScopePublic
	input.ContentSafetyConfig = safety
	input.DangerousCmd.DangerousCmdConfig = &safety.DangerousCmd
	if err := decodeStrictConfigJSON(raw, &input); err != nil {
		return false, err
	}
	changed := input.DangerousCmd.Semantic != nil
	if credential := input.Credential; credential != nil {
		safety.Credential = credential.CredentialConfig
		for _, mode := range []struct {
			name string
			raw  json.RawMessage
		}{
			{"userInputMode", credential.UserInputMode},
			{"toolResultMode", credential.ToolResultMode},
			{"toolArgumentMode", credential.ToolArgumentMode},
		} {
			if mode.raw == nil {
				continue
			}
			changed = true
			var value string
			if err := json.Unmarshal(mode.raw, &value); err != nil {
				return false, fmt.Errorf("credential.%s 必须是字符串: %w", mode.name, err)
			}
			if value != ContentSafetyModeAudit && value != ContentSafetyModeBlock && value != ContentSafetyModeMask {
				return false, fmt.Errorf("credential.%s 的值无效: %q", mode.name, value)
			}
			if mode.name == "userInputMode" && value == ContentSafetyModeMask {
				safety.SensitiveData.Mode = ContentSafetyModeMask
			}
		}
	}
	if candidate.SchemaVersion == 0 {
		migrateContentSafetyConfig(safety, input.Credential != nil)
	}
	// 此别名也存在于已带 schemaVersion 的配置，只在读入时转换。
	if gate := &safety.DangerousCmd.AIGate; gate.Protocol == "systemone" {
		gate.Protocol = "decisions"
		changed = true
	}
	return changed, nil
}

func applyPoolDefaults(candidate *Config) (bool, error) {
	needSave := false
	for _, set := range candidate.channelSets() {
		if *set.loadBalance == "" || (candidate.SchemaVersion == 0 && *set.loadBalance != "failover") {
			*set.loadBalance = "failover"
			needSave = true
		}
		normalized, changed, err := ensurePoolsAndAssignments(*set.pools, *set.upstreams)
		if err != nil {
			return false, fmt.Errorf("%s 分组配置无效: %w", set.name, err)
		}
		*set.pools = normalized
		needSave = needSave || changed
	}

	return needSave, nil
}

// migrateContentSafetyConfig 只处理无版本文件。退役字段已由 decodeStoredConfig 严格解码。
func migrateContentSafetyConfig(settings *ContentSafetyConfig, hasCredential bool) {
	defaults := DefaultContentSafetyConfig()
	info := &settings.SensitiveInfo
	if strings.TrimSpace(settings.SensitiveData.Mode) == "" {
		settings.SensitiveData.Mode = defaults.SensitiveData.Mode
	}
	if strings.TrimSpace(info.Mode) == "" {
		info.Mode = defaults.SensitiveInfo.Mode
	}
	if strings.TrimSpace(info.IPMaskScope) == "" {
		info.IPMaskScope = defaults.SensitiveInfo.IPMaskScope
	}
	if settings.DangerousCmd.AIGate.WaitSeconds == 0 {
		settings.DangerousCmd.AIGate.WaitSeconds = DefaultAIGateWaitSeconds
	}
	for _, list := range []*[]string{
		&settings.SensitiveWord.CustomWords, &info.EnabledRules,
		&settings.Credential.EnabledRules, &settings.DangerousCmd.EnabledRules,
	} {
		if *list == nil {
			*list = []string{}
		}
	}
	if !slices.Contains(info.EnabledRules, CredentialRuleAPIKey) {
		return
	}
	if !hasCredential {
		settings.Credential.Enabled = info.Enabled
		settings.SensitiveData.Mode = ContentSafetyModeMask
	}
	if !slices.Contains(settings.Credential.EnabledRules, CredentialRuleAPIKey) {
		settings.Credential.EnabledRules = append(settings.Credential.EnabledRules, CredentialRuleAPIKey)
	}
	info.EnabledRules = slices.DeleteFunc(info.EnabledRules, func(rule string) bool { return rule == CredentialRuleAPIKey })
	if len(info.EnabledRules) == 0 {
		info.Enabled = false
	}
}

func isNullJSON(raw []byte) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

func nonNullFields(data []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for name, raw := range fields {
		if isNullJSON(raw) {
			return nil, fmt.Errorf("%s 不能为 null", name)
		}
	}
	return fields, nil
}

// encoding/json 会将标量 null 当作未赋值。只对不允许空值的设置分组检查，不影响可空的历史字段。
func decodeValueSettings(data []byte, target any) error {
	if err := decodeStrictConfigJSON(data, target); err != nil {
		return err
	}
	if !bytes.Contains(data, []byte("null")) {
		return nil
	}
	_, err := nonNullFields(data)
	return err
}

// 旧下标只适用于尚未记录 status 的整组渠道，不参与运行时选渠。
func migrateChannelStatus(candidate *Config, selected map[string]int) {
	for _, set := range candidate.channelSets() {
		channels := *set.upstreams
		if len(channels) == 0 || slices.ContainsFunc(channels, func(c UpstreamConfig) bool { return c.Status != "" }) {
			continue
		}
		index := selected[set.kind]
		if index < 0 || index >= len(channels) {
			index = 0
		}
		for i := range channels {
			channels[i].Status = ChannelStatusDisabled
		}
		channels[index].Status = ChannelStatusActive
	}
}

func normalizeChannelListsIn(candidate *Config) bool {
	changed := false
	for _, set := range candidate.channelSets() {
		upstreams := *set.upstreams
		if candidate.SchemaVersion == 0 {
			changed = ensureUpstreamIDs(upstreams) || changed
		}
		// 旧身份由入口决定，与渠道实际连接的上游协议无关。
		for i := range upstreams {
			if upstreams[i].ClientIdentityMode != "compatibility" {
				continue
			}
			switch set.kind {
			case "messages", "gemini":
				upstreams[i].ClientIdentityMode = ClientIdentityClaudeCode
			case "responses", "chat":
				upstreams[i].ClientIdentityMode = ClientIdentityCodex
			default:
				upstreams[i].ClientIdentityMode = ClientIdentityAPI
			}
			changed = true
		}
		changed = normalizeUpstreamPriorities(upstreams) || changed
	}
	return changed
}

// 配置属于封闭契约；拒绝未知字段，避免拼写错误在下一次保存时静默消失。
func decodeStrictConfigJSON(data []byte, target any) error {
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return proxyConfigErrorf("配置必须是 JSON 对象")
	}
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

// 旧开关只补缺失协议；Gemini 入口始终使用 Antigravity CLI。
func migrateClientDisguise(candidate *Config, claude, codex *bool) bool {
	defaults := defaultClientDisguises()
	if claude != nil && *claude {
		defaults["messages"] = ClientDisguiseClaudeCode
	}
	if codex != nil && *codex {
		defaults["responses"] = ClientDisguiseCodex
	}
	identities := candidate.ClientDisguiseByProtocol
	if identities == nil {
		candidate.ClientDisguiseByProtocol = defaults
		return true
	}
	changed := claude != nil || codex != nil
	for protocol, identity := range defaults {
		current, ok := identities[protocol]
		if ok && protocol != "gemini" {
			identity = strings.TrimSpace(current)
		}
		if !ok || current != identity {
			identities[protocol] = identity
			changed = true
		}
	}
	return changed
}
