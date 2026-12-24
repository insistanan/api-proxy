package upstreamreq

import (
	"context"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// 未配置真实安装标识时只使用进程级标识，不每个请求随机生成。
// 有真实会话 ID 的请求使用会话派生值；这些值不冒充账号 UUID。
var disguiseInstallationID = uuid.NewString()
var fallbackDisguiseSessionID = uuid.NewSHA1(uuid.NameSpaceURL, []byte("api-proxy:"+disguiseInstallationID+":untracked-session")).String()

// 客户端身份类型：伪装注入的具体客户端身份，与上游协议解耦。
const (
	IdentityKindClaude      = "claude"
	IdentityKindCodex       = "codex"
	IdentityKindAntigravity = "antigravity"
	IdentityKindOpenCode    = "opencode"
)

func SeedDisguiseSession(headers http.Header, conversationID, identityKind string) {
	if strings.TrimSpace(conversationID) == "" {
		return
	}
	id := uuid.NewSHA1(uuid.NameSpaceURL, []byte("api-proxy:"+disguiseInstallationID+":"+conversationID)).String()
	if identityKind == IdentityKindCodex && headers.Get("session_id") == "" {
		headers.Set("session_id", id)
	}
	if identityKind == IdentityKindClaude && headers.Get("X-Claude-Code-Session-Id") == "" {
		headers.Set("X-Claude-Code-Session-Id", id)
	}
	if identityKind == IdentityKindOpenCode && headers.Get("x-opencode-session") == "" {
		headers.Set("x-opencode-session", id)
	}
}

// AntigravityVersion 只保存正文选用的版本，保活快照无需保留原请求上下文。
type AntigravityVersion struct{ value string }

type antigravityVersionKey struct{}

// AntigravityVersionFromContext 在更换取消上下文或创建保活快照时取出正文版本。
func AntigravityVersionFromContext(ctx context.Context) AntigravityVersion {
	version, _ := ctx.Value(antigravityVersionKey{}).(AntigravityVersion)
	return version
}

// Bind 将正文版本带到新的发送上下文。
func (v AntigravityVersion) Bind(ctx context.Context) context.Context {
	if v.value == "" {
		return ctx
	}
	return context.WithValue(ctx, antigravityVersionKey{}, v)
}

// ApplyDisguisedIdentity 按上游协议改写正文，成功后将身份头和版本绑定到出站请求。
func ApplyDisguisedIdentity(req *http.Request, body []byte, identityKind, bodyFormat string, stream bool) ([]byte, error) {
	headers := req.Header
	snap := DisguiseSnapshotFromContext(req.Context())
	switch identityKind {
	case IdentityKindClaude:
		version := snap.VersionsSnapshot().EffectiveClaude
		applyClaudeCodeDisguiseWithVersion(headers, stream, version)
		if bodyFormat == BodyFormatMessages {
			return applyClaudeCodeBodyDisguiseWithVersion(body, headers.Get("X-Claude-Code-Session-Id"), version), nil
		}
	case IdentityKindCodex:
		snap.ApplyCodexDisguise(headers, stream)
	case IdentityKindAntigravity:
		version := snap.VersionsSnapshot().EffectiveAntigravity
		rewrite := newAntigravityRewrite(snap, version)
		updated, err := rewrite.body(body, bodyFormat)
		if err != nil {
			return nil, err
		}
		applyAntigravityHeaders(headers, stream, version)
		snapshot := AntigravityVersion{value: version}
		*req = *req.WithContext(snapshot.Bind(WithDisguiseSnapshot(req.Context(), snap)))
		return updated, nil
	case IdentityKindOpenCode:
		snap.ApplyOpenCodeDisguise(headers, stream)
	}
	return body, nil
}

// SetClaudeFastBeta 仅增删 Fast 能力，保留其他 beta 声明和客户端身份。
func SetClaudeFastBeta(headers http.Header, enabled bool) {
	const beta = "fast-mode-2026-02-01"
	var flags []string
	found := false
	for _, line := range headers.Values("Anthropic-Beta") {
		for _, flag := range strings.Split(line, ",") {
			flag = strings.TrimSpace(flag)
			if strings.EqualFold(flag, beta) {
				found = true
			} else if flag != "" {
				flags = append(flags, flag)
			}
		}
	}
	if enabled {
		flags = append(flags, beta)
	} else if !found {
		return
	}
	if len(flags) == 0 {
		headers.Del("Anthropic-Beta")
	} else {
		headers.Set("Anthropic-Beta", strings.Join(flags, ","))
	}
}

// PrepareTargetIdentity 清除与目标协议不匹配的能力、身份和账号头。
// identityKind 非空时表示显式选择的伪装身份：对应身份的头组在任意协议上保留，
// 即使与 protocol 不同（跨协议伪装）；为空时保持按协议匹配的历史行为。
func PrepareTargetIdentity(headers http.Header, protocol string, compatibility bool, identityKind string) {
	for name := range headers {
		lower := strings.ToLower(name)
		// Messages 的能力声明属于目标协议，切换客户端身份时仍需保留。
		if protocol == "claude" && lower == "anthropic-beta" {
			continue
		}
		claudeHeader := strings.HasPrefix(lower, "x-claude-code-") || strings.HasPrefix(lower, "x-stainless-") || strings.HasPrefix(lower, "anthropic-") || lower == "x-app"
		codexHeader := strings.HasPrefix(lower, "x-codex-") || lower == "originator" || lower == "version" || lower == "session_id" || lower == "openai-beta"
		antigravityHeader := strings.HasPrefix(lower, "x-antigravity-")
		openCodeHeader := strings.HasPrefix(lower, "x-opencode-")
		// Account/组织身份必须来自上游凭据，不能透传下游客户端的账号。
		accountHeader := lower == "chatgpt-account-id" || lower == "openai-organization" || lower == "openai-project"
		// 显式身份优先于上游协议：伪装成其它客户端时，原协议的客户端头必须剥除。
		claudeMatched := identityKind == IdentityKindClaude || (identityKind == "" && protocol == "claude")
		codexMatched := identityKind == IdentityKindCodex || (identityKind == "" && protocol == "responses")
		antigravityMatched := identityKind == IdentityKindAntigravity
		openCodeMatched := identityKind == IdentityKindOpenCode
		if accountHeader ||
			(claudeHeader && !claudeMatched) ||
			(codexHeader && !codexMatched) ||
			(antigravityHeader && !antigravityMatched) ||
			(openCodeHeader && !openCodeMatched) {
			headers.Del(name)
			continue
		}
		// 不伪装时人格头一律剥除，仅保留协议级字段（anthropic-* / openai-beta）。
		if !compatibility && ((claudeHeader && !strings.HasPrefix(lower, "anthropic-")) ||
			(codexHeader && lower != "openai-beta") ||
			antigravityHeader ||
			openCodeHeader) {
			headers.Del(name)
		}
	}
	if protocol != "claude" && identityKind == IdentityKindClaude {
		// 跨协议保留 Claude Code 身份，但 Fast 声明仅适用于 Messages。
		SetClaudeFastBeta(headers, false)
	}
	if !compatibility {
		headers.Set("User-Agent", "api-proxy")
		headers.Del("Anthropic-Dangerous-Direct-Browser-Access")
	}
	// 协议必需字段与客户端伪装无关，Responses 转 Messages 的普通 API 模式也必须携带。
	if protocol == "claude" && headers.Get("Anthropic-Version") == "" {
		headers.Set("Anthropic-Version", "2023-06-01")
	}
}
