package config

import (
	"context"
	"fmt"
	"log"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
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
			case "", ClientIdentityInherit, ClientIdentityAPI, ClientIdentityLegacy,
				ClientIdentityClaudeCode, ClientIdentityCodex, ClientIdentityAntigravity, ClientIdentityOpenCode:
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
			upstream.channelKind = set.kind
			upstream.clientIdentitySupported = supportsClientIdentityKind(set.kind)
			upstream.inheritedClientIdentity = candidate.ClientDisguiseIdentity(set.kind)
			if GetChannelStatus(upstream) == ChannelStatusDeleted {
				continue
			}
			for _, baseURL := range upstream.GetAllBaseURLs() {
				for _, key := range upstream.GetEnabledAPIKeys() {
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
					if slices.Contains(upstream.DisabledAPIKeys, key) {
						continue
					}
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
	upstreamreq.SetDisguiseSettings(disguise.ClaudeCodeVersion, disguise.CodexVersion,
		disguise.AntigravityVersion, disguise.OpenCodeVersion, disguise.AutoUpdateFromRegistry)
	if err := upstreamreq.SetCustomIdentityPatterns(disguise.IdentityPatterns); err != nil {
		// validateSettings 已拦截非法正则；走到这里说明磁盘上存在绕过校验的数据，显式记录。
		log.Printf("[Config-Disguise] 自定义身份指纹规则发布失败，已保留现有规则: %v", err)
	}
	// DisguiseSettings 含 slice，不能直接 ==；DeepEqual 涵盖版本与指纹规则变化。
	if !reflect.DeepEqual(disguise, previousDisguise) {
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
	cm.mu.RUnlock()
	id := upstreamIdentity(upstream, upstream.GetEffectiveBaseURL(), apiKey)
	compatibility, identity := upstream.ResolveClientIdentity()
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
func (cm *ConfigManager) ClientCompatibilityEnabled(upstream *UpstreamConfig) bool {
	compatibility, _ := upstream.ResolveClientIdentity()
	return compatibility
}

// ClientIdentityModeFor 返回上游当前生效的具体身份模式，供固化点写入请求副本，
// 避免全局热更新导致正文与发送头不一致。不支持伪装的渠道返回 "api"。
func (cm *ConfigManager) ClientIdentityModeFor(upstream *UpstreamConfig) string {
	compatibility, identity := upstream.ResolveClientIdentity()
	if !compatibility {
		return ClientIdentityAPI
	}
	switch identity {
	case upstreamreq.IdentityKindClaude:
		return ClientIdentityClaudeCode
	case upstreamreq.IdentityKindAntigravity:
		return ClientIdentityAntigravity
	case upstreamreq.IdentityKindOpenCode:
		return ClientIdentityOpenCode
	default:
		return ClientIdentityCodex
	}
}

// 客户端身份模式取值。compatibility 为遗留值，等价「按入口协议选择默认身份」。
const (
	ClientIdentityInherit     = "inherit"
	ClientIdentityAPI         = "api"
	ClientIdentityLegacy      = "compatibility"
	ClientIdentityClaudeCode  = "claude-code"
	ClientIdentityCodex       = "codex"
	ClientIdentityAntigravity = "antigravity"
	ClientIdentityOpenCode    = "opencode"
)

// 全局伪装身份取值（ClientDisguiseByProtocol 的 value）。
const (
	ClientDisguiseOff         = "off"
	ClientDisguiseClaudeCode  = ClientIdentityClaudeCode
	ClientDisguiseCodex       = ClientIdentityCodex
	ClientDisguiseAntigravity = ClientIdentityAntigravity
	ClientDisguiseOpenCode    = ClientIdentityOpenCode
)

// ClientDisguiseProtocols 是按协议配置全局伪装的入口协议。
var ClientDisguiseProtocols = []string{"messages", "responses", "chat", "gemini"}

// supportsClientIdentityKind 判断入口协议是否允许客户端伪装。
func supportsClientIdentityKind(kind string) bool {
	return slices.Contains(ClientDisguiseProtocols, kind)
}

// IsClientDisguiseProtocol 校验伪装协议名。
func IsClientDisguiseProtocol(protocol string) bool {
	return slices.Contains(ClientDisguiseProtocols, protocol)
}

// IsClientDisguiseIdentity 校验全局身份取值。
func IsClientDisguiseIdentity(identity string) bool {
	switch identity {
	case ClientDisguiseOff, ClientDisguiseClaudeCode, ClientDisguiseCodex, ClientDisguiseAntigravity, ClientDisguiseOpenCode:
		return true
	default:
		return false
	}
}

// ClientDisguiseIdentity 返回指定协议的全局伪装身份，未配置时回退旧版布尔开关。
func (c Config) ClientDisguiseIdentity(protocol string) string {
	identity := strings.TrimSpace(c.ClientDisguiseByProtocol[protocol])
	if IsClientDisguiseIdentity(identity) {
		return identity
	}
	// 兼容尚未迁移的旧配置与直接构造 Config 的测试代码。
	switch protocol {
	case "messages":
		if c.ClaudeCodeDisguiseEnabled {
			return ClientDisguiseClaudeCode
		}
	case "responses":
		if c.CodexDisguiseEnabled {
			return ClientDisguiseCodex
		}
	}
	return ClientDisguiseOff
}

// identityKindForSetting 把全局身份配置映射为内部身份类型。
func identityKindForSetting(setting string) string {
	switch strings.TrimSpace(setting) {
	case ClientDisguiseClaudeCode:
		return upstreamreq.IdentityKindClaude
	case ClientDisguiseCodex:
		return upstreamreq.IdentityKindCodex
	case ClientDisguiseAntigravity:
		return upstreamreq.IdentityKindAntigravity
	case ClientDisguiseOpenCode:
		return upstreamreq.IdentityKindOpenCode
	default:
		return ""
	}
}

// ResolveClientIdentity 把渠道身份模式解析为「是否伪装 + 身份类型」。
// 继承模式读取发布快照时写入的 inheritedClientIdentity，因此与入口协议解耦。
// 可选参数 inherited 仅用于兼容旧调用/测试，生产路径不传。
func (u *UpstreamConfig) ResolveClientIdentity(inheritedOptional ...bool) (compatibility bool, identity string) {
	if u.noClientIdentity {
		return false, ""
	}
	if u.channelKind != "" && !u.clientIdentitySupported {
		return false, ""
	}
	switch strings.TrimSpace(u.ClientIdentityMode) {
	case ClientIdentityAPI:
		return false, ""
	case ClientIdentityClaudeCode:
		return true, upstreamreq.IdentityKindClaude
	case ClientIdentityCodex:
		return true, upstreamreq.IdentityKindCodex
	case ClientIdentityAntigravity:
		return true, upstreamreq.IdentityKindAntigravity
	case ClientIdentityOpenCode:
		return true, upstreamreq.IdentityKindOpenCode
	case ClientIdentityLegacy:
		return true, defaultIdentityKindForChannel(u.channelKind, u.ServiceType)
	default: // "" / inherit
		if len(inheritedOptional) > 0 {
			if inheritedOptional[0] {
				return true, defaultIdentityKindForProtocol(u.ServiceType)
			}
			return false, ""
		}
		identity := identityKindForSetting(u.inheritedClientIdentity)
		if identity == "" {
			return false, ""
		}
		return true, identity
	}
}

// defaultIdentityKindForChannel 按入口协议选择默认身份；入口未知时回退上游协议。
func defaultIdentityKindForChannel(channelKind, serviceType string) string {
	switch channelKind {
	case "messages", "gemini":
		return upstreamreq.IdentityKindClaude
	case "responses", "chat":
		return upstreamreq.IdentityKindCodex
	default:
		return defaultIdentityKindForProtocol(serviceType)
	}
}

// defaultIdentityKindForProtocol 是旧版按上游协议选择默认身份的逻辑，仅兼容旧调用。
func defaultIdentityKindForProtocol(serviceType string) string {
	if serviceType == "claude" {
		return upstreamreq.IdentityKindClaude
	}
	return upstreamreq.IdentityKindCodex
}

func cloneEffectiveConcurrency(limits []EffectiveConcurrencyLimit) []EffectiveConcurrencyLimit {
	return slices.Clone(limits)
}
