package upstreamreq

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
)

// DisguiseSnapshot 是客户端伪装版本、身份识别正则和 Antigravity 身份段的不可变快照。
// 每次配置变更、后台版本同步或提示词刷新都会构造新快照并原子发布，热路径读取零锁、无数据竞争；
// 请求入口将其绑定到 context.Context 后，同一请求及重试全程共享一致的伪装参数。
type DisguiseSnapshot struct {
	customClaude      string
	customCodex       string
	customAntigravity string
	customOpenCode    string
	autoUpdate        bool

	latestClaude      string
	latestCodex       string
	latestAntigravity string
	latestOpenCode    string

	versions          DisguiseVersionsSnapshot
	identityOpeners   []*regexp.Regexp
	antigravityPrompt *antigravityPromptSnapshot
}

// DisguiseStore 管理 DisguiseSnapshot 的串行更新与无锁发布。
type DisguiseStore struct {
	mu      sync.Mutex
	current atomic.Pointer[DisguiseSnapshot]
}

var defaultDisguiseStore = NewDisguiseStore()

// NewDisguiseStore 创建携带内置默认值与内置身份正则的独立伪装快照存储。
func NewDisguiseStore() *DisguiseStore {
	store := &DisguiseStore{}
	snap := &DisguiseSnapshot{
		identityOpeners: agentIdentityOpeners,
	}
	snap.versions = snap.computeVersions()
	store.current.Store(snap)
	return store
}

// CurrentDisguiseSnapshot 返回当前生效的不可变伪装快照（无锁原子读取）。
func CurrentDisguiseSnapshot() *DisguiseSnapshot {
	return defaultDisguiseStore.Snapshot()
}

type disguiseSnapshotKey struct{}

// WithDisguiseSnapshot 将不可变伪装快照绑定到请求上下文。
func WithDisguiseSnapshot(ctx context.Context, snap *DisguiseSnapshot) context.Context {
	if snap == nil {
		return ctx
	}
	return context.WithValue(ctx, disguiseSnapshotKey{}, snap)
}

// DisguiseSnapshotFromContext 读取绑定在请求上下文中的伪装快照；未绑定时返回当前全局快照。
func DisguiseSnapshotFromContext(ctx context.Context) *DisguiseSnapshot {
	if ctx != nil {
		if snap, ok := ctx.Value(disguiseSnapshotKey{}).(*DisguiseSnapshot); ok && snap != nil {
			return snap
		}
	}
	return CurrentDisguiseSnapshot()
}

// Snapshot 返回当前生效的不可变快照。
func (s *DisguiseStore) Snapshot() *DisguiseSnapshot {
	if s == nil {
		return defaultDisguiseStore.Snapshot()
	}
	return s.current.Load()
}

func (s *DisguiseStore) mutate(mutator func(next *DisguiseSnapshot)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.current.Load()
	mutator(&next)
	next.versions = next.computeVersions()
	s.current.Store(&next)
}

func (s *DisguiseStore) update(mutator func(next *DisguiseSnapshot) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := *s.current.Load()
	if err := mutator(&next); err != nil {
		return err
	}
	next.versions = next.computeVersions()
	s.current.Store(&next)
	return nil
}

// SetSettings 只发布本地设置，后台查询不得写回自定义版本。
func (s *DisguiseStore) SetSettings(claudeVer, codexVer, antigravityVer, opencodeVer string, autoUpdate bool) {
	s.mutate(func(next *DisguiseSnapshot) {
		next.customClaude = strings.TrimSpace(claudeVer)
		next.customCodex = strings.TrimSpace(codexVer)
		next.customAntigravity = strings.TrimSpace(antigravityVer)
		next.customOpenCode = strings.TrimSpace(opencodeVer)
		next.autoUpdate = autoUpdate
	})
}

// SetLatestVersions 仅更新查询成功的缓存；空值保留上次成功值。
func (s *DisguiseStore) SetLatestVersions(latestClaude, latestCodex, latestAntigravity, latestOpenCode string) {
	s.mutate(func(next *DisguiseSnapshot) {
		if v := strings.TrimSpace(latestClaude); v != "" {
			next.latestClaude = v
		}
		if v := strings.TrimSpace(latestCodex); v != "" {
			next.latestCodex = v
		}
		if v := strings.TrimSpace(latestAntigravity); v != "" {
			next.latestAntigravity = v
		}
		if v := strings.TrimSpace(latestOpenCode); v != "" {
			next.latestOpenCode = v
		}
	})
}

// SetCustomIdentityPatterns 全部编译成功后才发布新快照，保留内置规则的匹配优先级。
func (s *DisguiseStore) SetCustomIdentityPatterns(patterns []string) error {
	compiled := make([]*regexp.Regexp, 0, len(agentIdentityOpeners)+len(patterns))
	compiled = append(compiled, agentIdentityOpeners...)
	for _, pattern := range patterns {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		compiledPattern, err := regexp.Compile(pattern)
		if err != nil {
			return fmt.Errorf("身份指纹正则编译失败 %q: %w", pattern, err)
		}
		compiled = append(compiled, compiledPattern)
	}
	return s.update(func(next *DisguiseSnapshot) error {
		next.identityOpeners = compiled
		return nil
	})
}

// SetAntigravityIdentity 校验并发布远程 Antigravity 身份段快照。
func (s *DisguiseStore) SetAntigravityIdentity(version, source, identity string) error {
	if version == "" || source == "" {
		return fmt.Errorf("Antigravity 身份段缺少版本或来源")
	}
	if err := ValidateDisguiseVersion(version); err != nil {
		return err
	}
	if err := ValidateAntigravityIdentity(identity); err != nil {
		return err
	}
	promptSnap := &antigravityPromptSnapshot{
		AntigravityPromptStatus: AntigravityPromptStatus{Version: version, Source: source},
		text:                    identity,
	}
	return s.update(func(next *DisguiseSnapshot) error {
		next.antigravityPrompt = promptSnap
		return nil
	})
}

func (snap *DisguiseSnapshot) computeVersions() DisguiseVersionsSnapshot {
	effectiveAntigravity := snap.customAntigravity
	if effectiveAntigravity == "" {
		effectiveAntigravity = defaultAntigravityDisguiseVersion
		// 稳定版公开发布可能滞后于真实客户端的灰度版本，只在检测值更高时采用，
		// 避免把版本号降级到比实际流量更旧。
		if snap.autoUpdate && versionNewer(snap.latestAntigravity, effectiveAntigravity) {
			effectiveAntigravity = snap.latestAntigravity
		}
	}
	return DisguiseVersionsSnapshot{
		EffectiveClaude:      effectiveNpmVersionWithFlag(snap.customClaude, snap.latestClaude, defaultClaudeCodeDisguiseVersion, snap.autoUpdate),
		EffectiveCodex:       effectiveNpmVersionWithFlag(snap.customCodex, snap.latestCodex, defaultCodexDisguiseVersion, snap.autoUpdate),
		EffectiveAntigravity: effectiveAntigravity,
		EffectiveOpenCode:    effectiveNpmVersionWithFlag(snap.customOpenCode, snap.latestOpenCode, defaultOpenCodeDisguiseVersion, snap.autoUpdate),
		LatestClaude:         snap.latestClaude,
		LatestCodex:          snap.latestCodex,
		LatestAntigravity:    snap.latestAntigravity,
		LatestOpenCode:       snap.latestOpenCode,
	}
}

func effectiveNpmVersionWithFlag(custom, latest, builtin string, autoUpdate bool) string {
	if custom != "" {
		return custom
	}
	if autoUpdate && latest != "" {
		return latest
	}
	return builtin
}

// VersionsSnapshot 返回快照对应的所有客户端生效版本与最新检测版本。
func (snap *DisguiseSnapshot) VersionsSnapshot() DisguiseVersionsSnapshot {
	if snap == nil {
		return CurrentDisguiseSnapshot().versions
	}
	return snap.versions
}

// AntigravityIdentityStatus 返回快照对应的 Antigravity 身份段来源状态。
func (snap *DisguiseSnapshot) AntigravityIdentityStatus() AntigravityPromptStatus {
	if snap == nil {
		snap = CurrentDisguiseSnapshot()
	}
	if snap.antigravityPrompt != nil && snap.antigravityPrompt.Version == snap.versions.EffectiveAntigravity {
		return snap.antigravityPrompt.AntigravityPromptStatus
	}
	return AntigravityPromptStatus{Source: "builtin"}
}

func (snap *DisguiseSnapshot) antigravityPromptText(version string) string {
	if snap != nil && snap.antigravityPrompt != nil && snap.antigravityPrompt.Version == version {
		return snap.antigravityPrompt.text
	}
	return antigravityIdentityPrompt
}

func (snap *DisguiseSnapshot) openers() []*regexp.Regexp {
	if snap == nil || len(snap.identityOpeners) == 0 {
		return agentIdentityOpeners
	}
	return snap.identityOpeners
}

// ApplyClaudeCodeDisguise 使用快照中的版本号规范化 Claude Code 身份头。
func (snap *DisguiseSnapshot) ApplyClaudeCodeDisguise(headers http.Header, stream bool) {
	applyClaudeCodeDisguiseWithVersion(headers, stream, snap.VersionsSnapshot().EffectiveClaude)
}

// ApplyCodexDisguise 使用快照中的版本号规范化 Codex 身份头。
func (snap *DisguiseSnapshot) ApplyCodexDisguise(headers http.Header, stream bool) {
	applyCodexDisguiseWithVersion(headers, stream, snap.VersionsSnapshot().EffectiveCodex)
}

// ApplyAntigravityDisguise 使用快照中的版本号重写 Antigravity 身份头。
func (snap *DisguiseSnapshot) ApplyAntigravityDisguise(headers http.Header, stream bool) {
	applyAntigravityHeaders(headers, stream, snap.VersionsSnapshot().EffectiveAntigravity)
}

// ApplyOpenCodeDisguise 使用快照中的版本号重写 OpenCode 身份头。
func (snap *DisguiseSnapshot) ApplyOpenCodeDisguise(headers http.Header, stream bool) {
	applyOpenCodeDisguiseWithVersion(headers, stream, snap.VersionsSnapshot().EffectiveOpenCode)
}
