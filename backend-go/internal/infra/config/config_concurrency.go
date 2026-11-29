package config

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/orchestration/upstreamcontrol"
)

// EffectiveConcurrencyLimit 以 Key 下标展示组合，不额外暴露凭据或其摘要。
type EffectiveConcurrencyLimit struct {
	BaseURL        string `json:"baseUrl"`
	Protocol       string `json:"protocol"`
	KeyIndex       int    `json:"keyIndex"`
	MaxConcurrency int    `json:"maxConcurrency"`
}

func upstreamLists(candidate *Config) [][]UpstreamConfig {
	sets := candidate.channelSets()
	lists := make([][]UpstreamConfig, 0, len(sets))
	for _, set := range sets {
		lists = append(lists, *set.upstreams)
	}
	return lists
}

func validateConcurrency(candidate *Config) error {
	for _, list := range upstreamLists(candidate) {
		for _, upstream := range list {
			if GetChannelStatus(&upstream) == ChannelStatusDeleted {
				continue
			}
			if err := validateMaxConcurrency(upstream.MaxConcurrency); err != nil {
				return fmt.Errorf("渠道 %q 的最大并发必须是正整数", upstream.Name)
			}
			if err := validateBranchConcurrency(upstream.BranchConcurrencyLimit()); err != nil {
				return fmt.Errorf("渠道 %q: %w", upstream.Name, err)
			}
			switch upstream.ClientIdentityMode {
			case "", ClientIdentityInherit, ClientIdentityAPI, ClientIdentityLegacy, ClientIdentityClaudeCode, ClientIdentityCodex:
			default:
				return fmt.Errorf("渠道 %q 的客户端身份模式无效", upstream.Name)
			}
		}
	}
	return nil
}

// validateMaxConcurrency 是 maxConcurrency 正整数规则的唯一出处；
// 解码、更新与整包校验都调用它，避免三处各写一份判断。
func validateMaxConcurrency(value int) error {
	if value < 1 {
		return fmt.Errorf("maxConcurrency 必须是正整数")
	}
	return nil
}

// publishConfigLocked 是内存快照和派生准入表的唯一发布点，调用方持 cm.mu。
func (cm *ConfigManager) publishConfigLocked(candidate Config) {
	if cm.admission == nil {
		cm.admission = upstreamcontrol.NewController()
	}
	rules := make(map[upstreamcontrol.Identity]int)
	for _, set := range candidate.channelSets() {
		list := *set.upstreams
		for i := range list {
			upstream := &list[i]
			upstream.MaxBranchConcurrency = upstream.BranchConcurrencyLimit()
			upstream.upstreamProtocol = upstream.ServiceType
			if upstream.ServiceType == "openai" {
				switch set.kind {
				case "images", "embeddings", "decisions":
					upstream.upstreamProtocol = set.kind
				}
			}
			upstream.noClientIdentity = set.kind != "messages" && set.kind != "responses"
			if GetChannelStatus(upstream) == ChannelStatusDeleted {
				continue
			}
			for _, baseURL := range upstream.GetAllBaseURLs() {
				for _, key := range upstream.APIKeys {
					id := upstreamIdentity(upstream, baseURL, key)
					if old, exists := rules[id]; !exists || upstream.MaxConcurrency < old {
						rules[id] = upstream.MaxConcurrency
					}
				}
			}
		}
	}
	for _, list := range upstreamLists(&candidate) {
		for i := range list {
			upstream := &list[i]
			upstream.EffectiveConcurrency = nil
			seen := make(map[upstreamcontrol.Identity]bool)
			for _, baseURL := range upstream.GetAllBaseURLs() {
				for keyIndex, key := range upstream.APIKeys {
					id := upstreamIdentity(upstream, baseURL, key)
					if limit, exists := rules[id]; exists && !seen[id] {
						upstream.EffectiveConcurrency = append(upstream.EffectiveConcurrency, EffectiveConcurrencyLimit{BaseURL: baseURL, Protocol: upstream.upstreamProtocol, KeyIndex: keyIndex, MaxConcurrency: limit})
						seen[id] = true
					}
				}
			}
		}
	}
	cm.admission.Reconcile(rules)
	previousDisguise := cm.config.Settings.Disguise
	keepaliveEnabled := false
	keepaliveSince := make(map[string]time.Time)
	now := time.Now()
	for _, set := range candidate.channelSets() {
		for _, upstream := range *set.upstreams {
			status := GetChannelStatus(&upstream)
			if !upstream.CacheKeepalive.Enabled || upstream.CacheKeepalivePaused || status == ChannelStatusDeleted || !SupportsCacheKeepalive(set.kind, upstream.ServiceType) {
				continue
			}
			since, ok := cm.keepaliveSince[upstream.ID]
			if !ok {
				since = now
			}
			keepaliveSince[upstream.ID] = since
			if status == ChannelStatusActive {
				keepaliveEnabled = true
			}
		}
	}
	// 有效配置更新后旧请求不再用于付费重放；忽略促销计数等运行字段。
	configChanged := (len(cm.keepaliveSince) != 0 || len(keepaliveSince) != 0) && cacheKeepaliveConfigChanged(cm.config, candidate)
	if configChanged {
		cm.keepaliveRevision++
	}
	if cm.keepaliveChanges != nil && (configChanged || !maps.Equal(cm.keepaliveSince, keepaliveSince)) {
		select {
		case cm.keepaliveChanges <- struct{}{}:
		default:
		}
	}
	cm.keepaliveEnabled = keepaliveEnabled
	cm.keepaliveSince = keepaliveSince
	cm.config = candidate
	disguise := candidate.Settings.Disguise
	upstreamreq.SetDisguiseSettings(disguise.ClaudeCodeVersion, disguise.CodexVersion, disguise.AutoUpdateFromRegistry)
	if disguise != previousDisguise {
		select {
		case cm.disguiseChanges <- struct{}{}:
		default:
		}
	}
}

// DisguiseChanges 供唯一的伪装同步任务消费合并通知；其他设置不触发此通道。
func (cm *ConfigManager) DisguiseChanges() <-chan struct{} {
	return cm.disguiseChanges
}

// UpstreamRequestContext 必须使用本次实际 URL、上游协议和 Key，不能使用入口协议。
func (cm *ConfigManager) UpstreamRequestContext(ctx context.Context, upstream *UpstreamConfig, apiKey string) context.Context {
	cm.mu.RLock()
	controller := cm.admission
	claudeEnabled := cm.config.ClaudeCodeDisguiseEnabled
	codexEnabled := cm.config.CodexDisguiseEnabled
	cm.mu.RUnlock()
	id := upstreamIdentity(upstream, upstream.GetEffectiveBaseURL(), apiKey)
	compatibility, identity := ResolveUpstreamClientIdentity(upstream, claudeEnabled, codexEnabled)
	return upstreamcontrol.WithCandidate(ctx, controller, id, compatibility, identity)
}

func upstreamIdentity(upstream *UpstreamConfig, baseURL, apiKey string) upstreamcontrol.Identity {
	protocol := upstream.upstreamProtocol
	if protocol == "" {
		protocol = upstream.ServiceType
	}
	baseURL = strings.TrimSpace(baseURL)
	targetURL := upstreamreq.BuildUpstreamIdentityURL(baseURL, protocol, upstream.UseFullURL)
	return upstreamcontrol.NewIdentity(targetURL, protocol, apiKey)
}

// RequestIdentity 与准入表使用同一规范化规则，也供 Responses 链归属使用。
func (u *UpstreamConfig) RequestIdentity(apiKey string) upstreamcontrol.Identity {
	return upstreamIdentity(u, u.GetEffectiveBaseURL(), apiKey)
}

// UpstreamCooldowns 对已发布配置读取准入状态，不暴露 URL、明文凭据或可变控制器。
func (cm *ConfigManager) UpstreamCooldowns() map[string]int64 {
	cm.mu.RLock()
	controller := cm.admission
	cm.mu.RUnlock()
	result := make(map[string]int64)
	for id, until := range controller.Cooldowns() {
		result[id.Fingerprint()] = until.UnixMilli()
	}
	return result
}

// ClientCompatibilityEnabled 让辅助推理的正文构建与最终发送使用同一身份模式。
// 不含协议 gate：openai / gemini 上游的 Provider 不消费该模式，调用方无需重复判断。
func (cm *ConfigManager) ClientCompatibilityEnabled(upstream *UpstreamConfig) bool {
	cm.mu.RLock()
	claudeEnabled := cm.config.ClaudeCodeDisguiseEnabled
	codexEnabled := cm.config.CodexDisguiseEnabled
	cm.mu.RUnlock()
	compatibility, _ := upstream.ResolveClientIdentity(inheritedDisguiseEnabled(claudeEnabled, codexEnabled, upstream.ServiceType))
	return compatibility
}

// ClientIdentityModeFor 返回上游当前生效的具体身份模式，供固化点写入请求副本，
// 避免全局热更新导致正文与发送头不一致。含协议 gate：不支持伪装的上游返回 "api"。
func (cm *ConfigManager) ClientIdentityModeFor(upstream *UpstreamConfig) string {
	cm.mu.RLock()
	claudeEnabled := cm.config.ClaudeCodeDisguiseEnabled
	codexEnabled := cm.config.CodexDisguiseEnabled
	cm.mu.RUnlock()
	compatibility, identity := ResolveUpstreamClientIdentity(upstream, claudeEnabled, codexEnabled)
	if !compatibility {
		return ClientIdentityAPI
	}
	if identity == upstreamreq.IdentityKindClaude {
		return ClientIdentityClaudeCode
	}
	return ClientIdentityCodex
}

// inheritedDisguiseEnabled 按上游协议选择对应的全局伪装开关。
func inheritedDisguiseEnabled(claudeEnabled, codexEnabled bool, serviceType string) bool {
	if serviceType == "claude" {
		return claudeEnabled
	}
	return codexEnabled
}

// 客户端身份模式取值。compatibility 为遗留值，等价「按上游协议强制伪装」，
// 仅供旧配置解析；前端保存时写新值 claude-code / codex。
const (
	ClientIdentityInherit    = "inherit"
	ClientIdentityAPI        = "api"
	ClientIdentityLegacy     = "compatibility"
	ClientIdentityClaudeCode = "claude-code"
	ClientIdentityCodex      = "codex"
)

// defaultIdentityKind 返回继承模式下按上游协议选择的客户端身份。
func defaultIdentityKind(serviceType string) string {
	if serviceType == "claude" {
		return upstreamreq.IdentityKindClaude
	}
	return upstreamreq.IdentityKindCodex
}

// ResolveClientIdentity 把渠道身份模式解析为「是否伪装 + 身份类型」。
// inheritedEnabled 是调用方按上游协议选好的全局伪装开关；身份类型与上游协议解耦，
// 显式指定 claude-code / codex 时跨协议生效。
func (u *UpstreamConfig) ResolveClientIdentity(inheritedEnabled bool) (compatibility bool, identity string) {
	if u.noClientIdentity {
		return false, ""
	}
	switch strings.TrimSpace(u.ClientIdentityMode) {
	case ClientIdentityAPI:
		return false, ""
	case ClientIdentityClaudeCode:
		return true, upstreamreq.IdentityKindClaude
	case ClientIdentityCodex:
		return true, upstreamreq.IdentityKindCodex
	case ClientIdentityLegacy:
		return true, defaultIdentityKind(u.ServiceType)
	default: // "" / inherit
		if inheritedEnabled {
			return true, defaultIdentityKind(u.ServiceType)
		}
		return false, ""
	}
}

// ResolveUpstreamClientIdentity 是身份解析的统一入口：按上游协议选取全局开关完成
// 继承，再叠加协议 gate（仅 claude / responses 上游可伪装）。
func ResolveUpstreamClientIdentity(upstream *UpstreamConfig, claudeEnabled, codexEnabled bool) (bool, string) {
	compatibility, identity := upstream.ResolveClientIdentity(inheritedDisguiseEnabled(claudeEnabled, codexEnabled, upstream.ServiceType))
	if !compatibility {
		return false, ""
	}
	protocol := upstream.upstreamProtocol
	if protocol == "" {
		protocol = upstream.ServiceType
	}
	if protocol != "claude" && protocol != "responses" {
		return false, ""
	}
	return compatibility, identity
}

func cloneEffectiveConcurrency(limits []EffectiveConcurrencyLimit) []EffectiveConcurrencyLimit {
	return slices.Clone(limits)
}
