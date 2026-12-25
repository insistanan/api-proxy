package config

import (
	"fmt"
	"log"
	"net/url"
	"strings"
)

// normalizeAndValidateConfig 只修改独立候选。磁盘加载按实际的字段变化决定是否回写。
func normalizeAndValidateConfig(candidate *Config) (changed bool, err error) {
	defer func() {
		if err != nil && !IsConfigError(err) {
			err = &ConfigError{Message: err.Error(), Cause: err}
		}
	}()
	if candidate.SchemaVersion != currentConfigSchema {
		return false, proxyConfigErrorf("不支持的配置 schemaVersion: %d", candidate.SchemaVersion)
	}
	if search := candidate.Search; search != nil {
		if err := search.Validate(); err != nil {
			return false, fmt.Errorf("搜索配置无效: %w", err)
		}
		for i := range search.Channels {
			if search.Channels[i].Tags == nil {
				search.Channels[i].Tags = []string{}
				changed = true
			}
		}
	}
	seenIDs := make(map[string]struct{})
	for _, set := range candidate.channelSets() {
		if err := validateLoadBalanceStrategy(*set.loadBalance); err != nil {
			return false, err
		}
		for index := range *set.upstreams {
			upstream := &(*set.upstreams)[index]
			id := strings.TrimSpace(upstream.ID)
			if id == "" || id != upstream.ID {
				return false, proxyConfigErrorf("%s 渠道 %q 的稳定 ID 不能为空或含首尾空白", set.name, upstream.Name)
			}
			if _, exists := seenIDs[id]; exists {
				return false, proxyConfigErrorf("渠道 ID %q 重复，ID 必须跨协议唯一", id)
			}
			seenIDs[id] = struct{}{}
			if upstream.Status == ChannelStatusDeleted {
				continue
			}
			if upstream.Status == ChannelStatusActive && len(upstream.APIKeys) == 0 {
				upstream.Status = ChannelStatusSuspended
				changed = true
				log.Printf("[Config-Validate] 警告: %s 渠道 [%d] %s 没有配置 API key，已自动暂停", set.name, index, upstream.Name)
			}
			normalized, err := normalizeAndValidateChannel(set.kind, upstream)
			if err != nil {
				return false, fmt.Errorf("%s 渠道 %q 配置无效: %w", set.name, upstream.Name, err)
			}
			changed = changed || normalized
		}
		if err := validateAllModelMappingChannels(*set.upstreams); err != nil {
			return false, err
		}
	}
	if ai := NormalizeGlobalAISettings(candidate.Settings.AI); ai != candidate.Settings.AI {
		candidate.Settings.AI = ai
		changed = true
	}
	if err := validateSettings(candidate.Settings); err != nil {
		return false, err
	}
	if err := ValidateInsightsSettings(candidate.Insights); err != nil {
		return false, fmt.Errorf("对话复盘配置无效: %w", err)
	}
	if err := ValidateOfficialSkillsSettings(candidate.OfficialSkills); err != nil {
		return false, fmt.Errorf("内置技能配置无效: %w", err)
	}
	if err := validateProtocolFlags(candidate); err != nil {
		return false, err
	}
	if err := validateSafetyChannelReferences(candidate); err != nil {
		return false, err
	}
	return changed, validateAllVisionLayerConfigs(candidate)
}

func normalizeAndValidateChannel(kind string, upstream *UpstreamConfig) (bool, error) {
	changed := upstream.normalizeConnectionState()
	// 省略协议采用所在入口的原生协议；显式未知值始终拒绝。
	if upstream.ServiceType == "" {
		switch kind {
		case "messages":
			upstream.ServiceType = "claude"
		case "responses", "gemini":
			upstream.ServiceType = kind
		default:
			upstream.ServiceType = "openai"
		}
		changed = true
	}
	for _, mode := range []*string{&upstream.StreamMode, &upstream.GPTFastMode, &upstream.ClaudeFastMode, &upstream.PersistentMode} {
		if trimmed := strings.TrimSpace(*mode); trimmed != *mode {
			*mode = trimmed
			changed = true
		}
	}
	if err := validateChannelBasics(upstream); err != nil {
		return false, err
	}
	if err := validateUpstreamProxyConfig(upstream); err != nil {
		return false, err
	}
	paramsChanged, err := normalizeChannelParams(kind, upstream)
	if err != nil {
		return false, err
	}
	if err := validateChannelProtocol(kind, upstream); err != nil {
		return false, err
	}
	return changed || paramsChanged, ValidateCacheKeepalive(kind, upstream)
}

func validateChannelBasics(upstream *UpstreamConfig) error {
	switch upstream.Status {
	case ChannelStatusActive, ChannelStatusDisabled, ChannelStatusSuspended, ChannelStatusDeprecated:
	default:
		return proxyConfigErrorf("无效的渠道状态 %q", upstream.Status)
	}
	if err := validateMaxConcurrency(upstream.MaxConcurrency); err != nil {
		return err
	}
	if err := validateBranchConcurrency(upstream.MaxBranchConcurrency); err != nil {
		return err
	}
	if !IsClientIdentityMode(upstream.ClientIdentityMode) {
		return proxyConfigErrorf("客户端身份模式无效")
	}
	switch upstream.ServiceType {
	case "claude", "openai", "responses", "gemini":
	default:
		return proxyConfigErrorf("不支持的上游协议 %q", upstream.ServiceType)
	}
	urls := upstream.GetConfiguredBaseURLs()
	if len(upstream.BaseURLs) > 0 && upstream.BaseURL != "" {
		urls = append(append([]string{}, urls...), upstream.BaseURL)
	}
	if len(urls) == 0 {
		return proxyConfigErrorf("至少需要一个上游地址")
	}
	for _, address := range urls {
		parsed, err := url.Parse(address)
		if err != nil || strings.TrimSpace(address) != address || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Fragment != "" {
			return proxyConfigErrorf("上游地址必须是有效的 HTTP(S) URL，不能包含空白或 fragment")
		}
	}
	for _, key := range upstream.APIKeys {
		// 内置免费池使用明确的匿名凭据槽位。
		if upstream.BuiltinProvider == "kilo" && key == "" {
			continue
		}
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") {
			return proxyConfigErrorf("API Key 不能为空白或包含换行")
		}
	}
	return nil
}

func validateChannelProtocol(kind string, upstream *UpstreamConfig) error {
	if err := ValidateReasoningOptions(upstream); err != nil {
		return err
	}
	if err := validateChannelInferenceModes(kind, upstream); err != nil {
		return err
	}
	if err := validateChannelStreamMode(kind, upstream); err != nil {
		return err
	}
	switch kind {
	case "chat":
		if upstream.ServiceType != "openai" {
			return proxyConfigErrorf("Chat 入口只支持 OpenAI Chat 上游协议（openai）")
		}
		return nil
	case "images":
		return ValidateImagesUpstream(upstream)
	case "embeddings":
		return ValidateEmbeddingsUpstream(upstream)
	case "decisions":
		return ValidateDecisionsUpstream(upstream)
	default:
		return nil
	}
}

func validateSettings(settings SettingsConfig) error {
	if err := ValidateGlobalAISettings(settings.AI); err != nil {
		return err
	}
	if err := ValidateScheduleSettings(settings.Schedules); err != nil {
		return err
	}
	if err := ValidateGatewaySettings(settings.Gateway); err != nil {
		return err
	}
	if err := ValidateDisguiseSettings(settings.Disguise); err != nil {
		return err
	}
	if err := ValidateProxyURL(settings.Network.UpstreamProxyURL); err != nil {
		return err
	}
	if err := ValidateContentSafetyConfig(settings.ContentSafety); err != nil {
		return fmt.Errorf("内容安全配置无效: %w", err)
	}
	if err := ValidatePromptSettings(settings.Prompts); err != nil {
		return err
	}
	return ValidateExtensionsSettings(settings.Extensions)
}

// ValidateDecisionsUpstream 校验决策渠道。该协议按请求原样透传到
// {baseUrl}/v1/decisions，上游采用 Bearer 鉴权的 JSON 接口（openai 渠道类型）。
func ValidateDecisionsUpstream(upstream *UpstreamConfig) error {
	if upstream == nil {
		return &ConfigError{Message: "Decisions 渠道配置不能为空"}
	}
	return validateOpenAIServiceType(upstream, "Decisions 渠道的上游协议仅支持 OpenAI 兼容 JSON 接口（openai）")
}

const DefaultBranchConcurrency = 3

func validateBranchConcurrency(value int) error {
	if value < 1 || int64(value) > 9007199254740991 {
		return fmt.Errorf("maxBranchConcurrency 必须是大于零的安全整数")
	}
	return nil
}

func validateChannelInferenceModes(kind string, up *UpstreamConfig) error {
	for _, field := range []struct{ name, protocol, mode string }{
		{"GPT Fast", "responses", up.GPTFastMode},
		{"GPT Persistent", "responses", up.PersistentMode},
		{"Claude Fast", "claude", up.ClaudeFastMode},
	} {
		switch field.mode {
		case "", "inherit":
			continue
		case "on", "off":
			if !IsConversationChannelKind(kind) || up.ServiceType != field.protocol {
				return proxyConfigErrorf("%s 仅适用于 %s 对话上游", field.name, field.protocol)
			}
		default:
			return proxyConfigErrorf("无效的 %s 模式 %q", field.name, field.mode)
		}
	}
	return nil
}

// ResolveStreamMode 不修改客户端请求，只选择本次上游的传输方式。
func (u *UpstreamConfig) ResolveStreamMode(requested bool) bool {
	if u == nil {
		return requested
	}
	switch u.StreamMode {
	case "stream":
		return true
	case "non_stream":
		return false
	default:
		return requested
	}
}

func validateChannelStreamMode(kind string, upstream *UpstreamConfig) error {
	switch upstream.StreamMode {
	case "", "inherit":
		return nil
	case "stream", "non_stream":
		if IsConversationChannelKind(kind) {
			return nil
		}
		return proxyConfigErrorf("%s 渠道不支持对话流式模式", kind)
	default:
		return proxyConfigErrorf("无效的上游响应方式 %q", upstream.StreamMode)
	}
}
