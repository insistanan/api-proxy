package clients

import (
	"context"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"log"
	"net/http"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
)

// DisguiseSyncStatus 区分设置保存和远程查询，保留各客户端最后成功时间及错误。
type DisguiseSyncStatus struct {
	Syncing                        bool   `json:"syncing"`
	LastAttemptAt                  int64  `json:"lastAttemptAt"`
	ClaudeLastSuccessAt            int64  `json:"claudeLastSuccessAt"`
	CodexLastSuccessAt             int64  `json:"codexLastSuccessAt"`
	AntigravityLastSuccessAt       int64  `json:"antigravityLastSuccessAt"`
	OpenCodeLastSuccessAt          int64  `json:"opencodeLastSuccessAt"`
	ClaudeError                    string `json:"claudeError"`
	CodexError                     string `json:"codexError"`
	AntigravityError               string `json:"antigravityError"`
	OpenCodeError                  string `json:"opencodeError"`
	AntigravityPromptError         string `json:"antigravityPromptError"`
	AntigravityPromptLastSuccessAt int64  `json:"antigravityPromptLastSuccessAt"`
}

// DisguiseSyncer 串行处理手动、配置变更和定时刷新；停止时取消网络请求并等待退出。
type DisguiseSyncer struct {
	cfgManager *config.ConfigManager
	ctx        context.Context
	cancel     context.CancelFunc
	refresh    chan struct{}
	done       chan struct{}
	mu         sync.RWMutex
	status     DisguiseSyncStatus
}

func StartDisguiseAutoSync(cfgManager *config.ConfigManager) *DisguiseSyncer {
	ctx, cancel := context.WithCancel(context.Background())
	syncer := &DisguiseSyncer{
		cfgManager: cfgManager,
		ctx:        ctx,
		cancel:     cancel,
		refresh:    make(chan struct{}, 1),
		done:       make(chan struct{}),
	}
	go syncer.run()
	return syncer
}

func (s *DisguiseSyncer) Stop() {
	s.cancel()
	<-s.done
}

func (s *DisguiseSyncer) Status() DisguiseSyncStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.status
}

// RequestSync 手动查询只更新 latest 观测缓存，不改变自动跟随开关或自定义版本。
func (s *DisguiseSyncer) RequestSync() bool {
	if s.ctx.Err() != nil {
		return false
	}
	select {
	case s.refresh <- struct{}{}:
	default:
	}
	return true
}

func (s *DisguiseSyncer) run() {
	defer close(s.done)
	ticker := time.NewTicker(6 * time.Hour)
	defer ticker.Stop()
	// 配置管理器初次发布时已经应用本地版本，并排入首个变更事件。
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.refresh:
			s.syncOnce(true, true)
		case <-s.cfgManager.DisguiseChanges():
			s.syncOnce(false, true)
		case <-ticker.C:
			s.syncOnce(false, false)
		}
	}
}

func (s *DisguiseSyncer) syncOnce(manual, refreshPrompt bool) {
	if s.ctx.Err() != nil {
		return
	}
	autoUpdate := s.cfgManager.GetSettings().Disguise.AutoUpdateFromRegistry
	if !manual && !autoUpdate {
		if refreshPrompt {
			s.syncAntigravityPrompt()
		}
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	s.mu.Lock()
	s.status.Syncing = true
	s.status.LastAttemptAt = time.Now().UnixMilli()
	s.mu.Unlock()

	type fetchResult struct {
		kind string // claude / codex / antigravity / opencode
		ver  string
		err  string
	}
	results := make(chan fetchResult, 4)
	go func() {
		ver, err := FetchNpmLatestVersionUsing(ctx, "@anthropic-ai/claude-code", s.registryGet)
		results <- fetchResult{kind: "claude", ver: ver, err: err}
	}()
	go func() {
		ver, err := FetchNpmLatestVersionUsing(ctx, "@openai/codex", s.registryGet)
		results <- fetchResult{kind: "codex", ver: ver, err: err}
	}()
	go func() {
		ver, err := FetchAntigravityLatestVersionUsing(ctx, s.registryGet)
		results <- fetchResult{kind: "antigravity", ver: ver, err: err}
	}()
	go func() {
		ver, err := FetchNpmLatestVersionUsing(ctx, toolSpecs["opencode"].npmPackage, s.registryGet)
		results <- fetchResult{kind: "opencode", ver: ver, err: err}
	}()

	var claude, codex, antigravity, opencode fetchResult
	// HTTP 请求继承应用 context；必须收完结果，Stop 才能完整等待后台任务。
	for i := 0; i < 4; i++ {
		result := <-results
		switch result.kind {
		case "claude":
			claude = result
		case "codex":
			codex = result
		case "antigravity":
			antigravity = result
		case "opencode":
			opencode = result
		}
	}
	upstreamreq.SetDisguiseLatestVersions(claude.ver, codex.ver, antigravity.ver, opencode.ver)
	now := time.Now().UnixMilli()
	s.mu.Lock()
	s.status.ClaudeError = claude.err
	s.status.CodexError = codex.err
	s.status.AntigravityError = antigravity.err
	s.status.OpenCodeError = opencode.err
	if claude.err == "" {
		s.status.ClaudeLastSuccessAt = now
	}
	if codex.err == "" {
		s.status.CodexLastSuccessAt = now
	}
	if antigravity.err == "" {
		s.status.AntigravityLastSuccessAt = now
	}
	if opencode.err == "" {
		s.status.OpenCodeLastSuccessAt = now
	}
	s.mu.Unlock()
	if claude.err != "" || codex.err != "" || antigravity.err != "" || opencode.err != "" {
		log.Printf("[Disguise-Sync] 版本查询失败: Claude Code=%s, Codex=%s, Antigravity=%s, OpenCode=%s", claude.err, codex.err, antigravity.err, opencode.err)
	} else {
		log.Printf("[Disguise-Sync] 官方最新版本已查询: Claude Code=%s, Codex=%s, Antigravity=%s, OpenCode=%s", claude.ver, codex.ver, antigravity.ver, opencode.ver)
	}
	s.syncAntigravityPrompt()
}

// 提示词与生效的伪装版本精确对应；自定义固定版本也应在配置变更后立即同步。
func (s *DisguiseSyncer) syncAntigravityPrompt() {
	if s.ctx.Err() != nil {
		return
	}
	s.mu.Lock()
	s.status.Syncing = true
	s.status.LastAttemptAt = time.Now().UnixMilli()
	s.mu.Unlock()
	// 独立超时，避免版本查询耗尽提示词下载预算。
	promptCtx, promptCancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer promptCancel()
	_, _, version, _, _, _, _, _ := upstreamreq.GetEffectiveDisguiseVersions()
	identity, source, promptErr := FetchAntigravityIdentityUsing(promptCtx, version, s.registryGet)
	if promptErr == nil {
		promptErr = upstreamreq.SetAntigravityIdentity(version, source, identity)
	}
	s.mu.Lock()
	s.status.Syncing = false
	s.status.AntigravityPromptError = ""
	if promptErr != nil {
		s.status.AntigravityPromptError = promptErr.Error()
	} else {
		s.status.AntigravityPromptLastSuccessAt = time.Now().UnixMilli()
	}
	s.mu.Unlock()
	if promptErr != nil {
		log.Printf("[Disguise-Sync] Antigravity 身份提示词同步失败: %v", promptErr)
	}
}

// registryGet 与推理请求共用网络出口，遵守设置页的全局上游代理。
func (s *DisguiseSyncer) registryGet(ctx context.Context, url string) ([]byte, int, error) {
	proxyURL, err := s.cfgManager.ResolveUpstreamProxyURL(&config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ProxyMode: config.ProxyModeInherit}})
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "api-proxy-disguise-sync")
	req.Header.Set("Accept", "application/json")
	resp, err := httpclient.Send(req, httpclient.SendOptions{
		Timeout: 10 * time.Second, ProxyURL: proxyURL,
		ResponseHeaderTimeout: time.Duration(s.cfgManager.GetGatewaySettings().ResponseHeaderTimeout) * time.Second,
	})
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	// 同一出口读取版本元数据和提示词归档，统一限制响应大小。
	body, err := httpclient.ReadLimitedBody(resp.Body, resp.ContentLength, 4<<20)
	return body, resp.StatusCode, err
}
