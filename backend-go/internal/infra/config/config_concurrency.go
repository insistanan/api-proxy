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
	sets := candidate.channelSets()
	for _, set := range sets {
		list := *set.upstreams
		for i := range list {
			upstream := &list[i]
			if upstream.Status == ChannelStatusDeleted {
				continue
			}
			upstream.upstreamProtocol = upstream.ServiceType
			if upstream.ServiceType == "openai" {
				switch set.kind {
				case "images", "embeddings", "decisions":
					upstream.upstreamProtocol = set.kind
				}
			}
			upstream.channelKind = set.kind
			upstream.inheritedClientIdentity = candidate.ClientDisguiseByProtocol[set.kind]
			keys := upstream.GetEnabledAPIKeys()
			for _, baseURL := range upstream.GetAllBaseURLs() {
				for _, key := range keys {
					id := upstreamIdentity(upstream, baseURL, key)
					if old, exists := rules[id]; !exists || upstream.MaxConcurrency < old {
						rules[id] = upstream.MaxConcurrency
					}
				}
			}
		}
	}
	for _, set := range sets {
		list := *set.upstreams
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
	if candidate.Search != nil {
		for _, ch := range candidate.Search.Channels {
			if !ch.Enabled {
				continue
			}
			id := ch.identity()
			limit := ch.MaxConcurrent
			if limit == 0 {
				limit = upstreamcontrol.DefaultConcurrency
			}
			if existing, ok := rules[id]; !ok || limit < existing {
				rules[id] = limit
			}
		}
	}
	cm.admission.Reconcile(rules)
	previousDisguise := cm.config.Settings.Disguise
	keepaliveEnabled := false
	keepaliveSince := make(map[string]time.Time)
	now := time.Now()
	for _, set := range sets {
		for _, upstream := range *set.upstreams {
			status := upstream.Status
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
	keepaliveChanged := configChanged || !maps.Equal(cm.keepaliveSince, keepaliveSince)
	cm.keepaliveEnabled = keepaliveEnabled
	cm.keepaliveSince = keepaliveSince
	if cm.contentSafetyRevision == 0 || !reflect.DeepEqual(cm.config.Settings.ContentSafety, candidate.Settings.ContentSafety) {
		cm.contentSafetyRevision++
	}
	cm.config = candidate
	disguise := candidate.Settings.Disguise
	upstreamreq.SetDisguiseSettings(disguise.ClaudeCodeVersion, disguise.CodexVersion,
		disguise.AntigravityVersion, disguise.OpenCodeVersion, disguise.AutoUpdateFromRegistry)
	if err := upstreamreq.SetCustomIdentityPatterns(disguise.IdentityPatterns); err != nil {
		// validateSettings 已拦截非法正则；走到这里说明磁盘上存在绕过校验的数据，显式记录。
		log.Printf("[Config-Disguise] 自定义身份指纹规则发布失败，已保留现有规则: %v", err)
	}
	// 通知消费者现在直接读取快照，发布必须先于通知，避免读旧版本后漏掉更新。
	cm.publishReadSnapshotLocked()
	if cm.keepaliveChanges != nil && keepaliveChanged {
		select {
		case cm.keepaliveChanges <- struct{}{}:
		default:
		}
	}
	// DisguiseSettings 含 slice，不能直接 ==；DeepEqual 涵盖版本与指纹规则变化。
	if !reflect.DeepEqual(disguise, previousDisguise) {
		select {
		case cm.disguiseChanges <- struct{}{}:
		default:
		}
	}
}

func (ch SearchChannel) identity() upstreamcontrol.Identity {
	return upstreamcontrol.NewIdentity(strings.TrimRight(ch.URL, "/"), "search:"+ch.Provider, ch.Key)
}

func (cm *ConfigManager) AcquireSearch(ctx context.Context, ch SearchChannel) (*upstreamcontrol.Lease, error) {
	lease, _, err := cm.readSnapshot().admission.Acquire(ctx, ch.identity())
	return lease, err
}

// DisguiseChanges 供唯一的伪装同步任务消费合并通知；其他设置不触发此通道。
func (cm *ConfigManager) DisguiseChanges() <-chan struct{} {
	return cm.disguiseChanges
}

// UpstreamRequestContext 必须使用本次实际 URL、上游协议和 Key，不能使用入口协议。
func (cm *ConfigManager) UpstreamRequestContext(ctx context.Context, upstream *UpstreamConfig, apiKey string) context.Context {
	controller := cm.readSnapshot().admission
	id := upstreamIdentity(upstream, upstream.GetEffectiveBaseURL(), apiKey)
	compatibility, identity := upstream.ResolveClientIdentity()
	return upstreamcontrol.WithCandidate(ctx, upstreamcontrol.Candidate{
		Controller: controller, Identity: id, Compatibility: compatibility, IdentityKind: identity, Ignore429: upstream.Ignore429,
	})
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

// RetryCooldown 按实际候选查询共享冷却，和最终发送使用同一身份规则。
func (cm *ConfigManager) RetryCooldown(ctx context.Context, upstream *UpstreamConfig, apiKey string) upstreamcontrol.Cooldown {
	return cm.readSnapshot().admission.RetryCooldown(ctx, upstream.RequestIdentity(apiKey), upstream.Ignore429)
}

// UpstreamCooldowns 对已发布配置读取准入状态，不暴露 URL、明文凭据或可变控制器。
func (cm *ConfigManager) UpstreamCooldowns() map[string]int64 {
	controller := cm.readSnapshot().admission
	result := make(map[string]int64)
	for id, until := range controller.Cooldowns() {
		result[id.Fingerprint()] = until.UnixMilli()
	}
	return result
}

// BindClientIdentity 按指定入口为临时探测渠道绑定身份。已发布渠道直接使用其快照。
func (cm *ConfigManager) BindClientIdentity(upstream *UpstreamConfig, kind string) error {
	cfg := &cm.readSnapshot().config
	if _, err := cfg.channelSetFor(kind); err != nil {
		return err
	}
	upstream.channelKind = kind
	upstream.inheritedClientIdentity = cfg.ClientDisguiseByProtocol[kind]
	return nil
}

// 客户端身份模式取值。
const (
	ClientIdentityInherit     = "inherit"
	ClientIdentityAPI         = "api"
	ClientIdentityClaudeCode  = "claude-code"
	ClientIdentityCodex       = "codex"
	ClientIdentityAntigravity = "antigravity"
	ClientIdentityOpenCode    = "opencode"
)

// IsClientIdentityMode 校验渠道配置与临时模型发现请求使用的身份模式。
func IsClientIdentityMode(mode string) bool {
	switch mode {
	case "", ClientIdentityInherit, ClientIdentityAPI, ClientIdentityClaudeCode, ClientIdentityCodex, ClientIdentityAntigravity, ClientIdentityOpenCode:
		return true
	default:
		return false
	}
}

// 全局伪装身份取值（ClientDisguiseByProtocol 的 value）。
const (
	ClientDisguiseOff         = "off"
	ClientDisguiseClaudeCode  = ClientIdentityClaudeCode
	ClientDisguiseCodex       = ClientIdentityCodex
	ClientDisguiseAntigravity = ClientIdentityAntigravity
	ClientDisguiseOpenCode    = ClientIdentityOpenCode
)

func defaultClientDisguises() map[string]string {
	return map[string]string{
		"messages":  ClientDisguiseOff,
		"responses": ClientDisguiseOff,
		"chat":      ClientDisguiseOff,
		"gemini":    ClientDisguiseAntigravity,
	}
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

// identityKindForSetting 把全局身份配置映射为内部身份类型。
func identityKindForSetting(setting string) string {
	switch setting {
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

// EffectiveClientIdentityMode 直接固定快照中的身份，请求正文和发送头使用同一模式。
func (u *UpstreamConfig) EffectiveClientIdentityMode() string {
	if u.channelKind != "" && !IsConversationChannelKind(u.channelKind) {
		return ClientIdentityAPI
	}
	mode := u.ClientIdentityMode
	if mode == "" || mode == ClientIdentityInherit {
		mode = u.inheritedClientIdentity
	}
	if mode == "" || mode == ClientDisguiseOff {
		return ClientIdentityAPI
	}
	return mode
}

// ResolveClientIdentity 将生效模式映射为请求使用的身份类型。
func (u *UpstreamConfig) ResolveClientIdentity() (bool, string) {
	identity := identityKindForSetting(u.EffectiveClientIdentityMode())
	return identity != "", identity
}
