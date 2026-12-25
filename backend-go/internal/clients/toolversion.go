package clients

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
)

// CLI 工具版本检测：为客户端配置页提供
// "当前版本 + 官方最新版本 + 安装命令"展示数据。
//
// 设计要点（参考 cc-switch 的实现并按本项目情况裁剪）：
//   - 当前版本：exec.LookPath 定位后跑 `{tool} --version`，正则提取版本号；
//     Windows 上 npm 全局安装的 CLI 是 .cmd/.bat 脚本，需经 cmd /c（同 codex_models.go）。
//     未找到命令视为"未安装"，不算错误。
//   - 最新版本：npm dist-tags；Antigravity 使用官方 GitHub Releases。
//   - 缓存：per-tool 互斥锁 + 结果缓存，TTL 1 小时；锁内探测，同工具并发请求在锁上
//     排队，拿锁后先复查缓存避免重复探测；force=true 绕过 TTL。
//   - 当前版本与最新版本独立探测、独立过期，一端失败不影响另一端的有效缓存。

const (
	// toolVersionCacheTTL 成功的版本检测结果有效期。
	toolVersionCacheTTL = time.Hour
	// 探测失败仅短暂缓存，网络恢复后不必等一小时或手动强制刷新。
	toolVersionFailureCacheTTL = time.Minute
	// toolVersionProbeTimeout 单次 `--version` 子进程超时。
	toolVersionProbeTimeout = 10 * time.Second
	// toolVersionHTTPTimeout npm registry 请求超时。
	toolVersionHTTPTimeout = 15 * time.Second
)

// toolVersionRe 从 `--version` 输出提取首个 x.y.z 版本号（允许 -beta.1 之类预发布后缀）。
var toolVersionRe = regexp.MustCompile(`\d+\.\d+\.\d+(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?`)

// toolSpec 受支持工具的静态描述。
type toolSpec struct {
	// command 与页面工具标识不同时显式指定，例如 antigravity 对应 agy。
	command       string
	latestVersion func(context.Context, func(context.Context, string) ([]byte, int, error)) (string, string)
	// npmPackage npm registry 包名，用于最新版本查询。
	npmPackage string
	// displayName 页面展示名。
	displayName string
	// installWindows Windows 安装命令。
	installWindows string
	// installUnix macOS / Linux 安装命令。
	installUnix string
}

func (spec toolSpec) fetchLatest(ctx context.Context, get func(context.Context, string) ([]byte, int, error)) (string, string) {
	if spec.latestVersion != nil {
		return spec.latestVersion(ctx, get)
	}
	return fetchNpmLatestVersionUsing(ctx, spec.npmPackage, get)
}

// unixNpmInstall 构造 npm 全局安装命令。
func unixNpmInstall(pkg string) string {
	return fmt.Sprintf("npm i -g %s@latest", pkg)
}

// unixScriptInstall 用 curl 下载官方安装脚本到临时文件后交给 bash 执行。
// 不用 `curl ... | bash` 管道形式：默认 shell 可能是 dash/ash，无法假设支持
// `set -o pipefail`，curl 失败无法稳定传导为整条命令失败（参考 cc-switch 的做法）。
func unixScriptInstall(url string) string {
	return fmt.Sprintf(
		"bash -c 'tmp=$(mktemp) && curl -fsSL %s -o $tmp && bash $tmp; status=$?; rm -f $tmp; exit $status'",
		url,
	)
}

var toolSpecs = map[string]toolSpec{
	"antigravity": {
		command:        "agy",
		displayName:    "Antigravity CLI",
		latestVersion:  fetchAntigravityLatestVersionUsing,
		installWindows: "irm https://antigravity.google/cli/install.ps1 | iex",
		installUnix:    unixScriptInstall("https://antigravity.google/cli/install.sh"),
	},
	"claude": {
		npmPackage:     "@anthropic-ai/claude-code",
		displayName:    "Claude Code",
		installWindows: unixNpmInstall("@anthropic-ai/claude-code"),
		installUnix:    unixScriptInstall("https://claude.ai/install.sh"),
	},
	"codex": {
		npmPackage:     "@openai/codex",
		displayName:    "Codex",
		installWindows: unixNpmInstall("@openai/codex"),
		installUnix:    unixNpmInstall("@openai/codex"),
	},
	// OpenCode 2 使用独立的 npm 包 @opencode/cli 与 /v2 安装脚本；V1 的 opencode-ai
	// 不再作为最新版本来源，但 `opencode --version` 仍能识别 V1 已安装版本。
	"opencode": {
		npmPackage:     "@opencode/cli",
		displayName:    "OpenCode",
		installWindows: unixNpmInstall("@opencode/cli"),
		installUnix:    unixScriptInstall("https://opencode.ai/v2/install"),
	},
	"pi": {
		npmPackage:     "@earendil-works/pi-coding-agent",
		displayName:    "Pi",
		installWindows: unixNpmInstall("@earendil-works/pi-coding-agent"),
		installUnix:    unixNpmInstall("@earendil-works/pi-coding-agent"),
	},
	// DSH（DeepSeek Harness）：官方 npm 包 @deepseek-ai/dsh，CLI 命令名 dsh，
	// 亦可免安装经 `npx @deepseek-ai/dsh web` 启动（开发者预览阶段演进较快）。
	"dsh": {
		npmPackage:     "@deepseek-ai/dsh",
		displayName:    "DSH",
		installWindows: unixNpmInstall("@deepseek-ai/dsh"),
		installUnix:    unixNpmInstall("@deepseek-ai/dsh"),
	},
}

// ToolVersionResult 一次检测的完整结果（也是缓存值与 API 响应体）。
type ToolVersionResult struct {
	Tool         string `json:"tool"`
	DisplayName  string `json:"displayName"`
	Current      string `json:"current"`      // 当前版本，空 = 未安装
	CurrentError string `json:"currentError"` // 当前版本探测失败原因（未安装不算）
	Latest       string `json:"latest"`       // 官方最新版本，空 = 未知
	LatestError  string `json:"latestError"`  // 最新版本查询失败原因
	InstallCmd   string `json:"installCmd"`   // 当前平台的安装命令
	// DetectedAt 结果生成时间（Unix 毫秒），前端可展示"检测于 xx:xx"。
	DetectedAt int64 `json:"detectedAt"`
}

// toolVersionState 持锁发布完整结果，两端探测按各自时间独立过期。
type toolVersionState struct {
	mu        sync.Mutex
	result    ToolVersionResult
	currentAt time.Time
	latestAt  time.Time
}

var (
	toolVersionStatesMu sync.Mutex
	toolVersionStates   = map[string]*toolVersionState{}
	// toolVersionHTTPGet 包级变量便于测试注入。
	toolVersionHTTPGet = httpGetDefault
	// toolVersionProbeLocal 包级变量便于测试注入。
	toolVersionProbeLocal = probeLocalToolVersion
)

func getToolVersionState(tool string) *toolVersionState {
	toolVersionStatesMu.Lock()
	defer toolVersionStatesMu.Unlock()
	if state, ok := toolVersionStates[tool]; ok {
		return state
	}
	state := &toolVersionState{}
	toolVersionStates[tool] = state
	return state
}

func httpGetDefault(ctx context.Context, url string) ([]byte, int, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, 0, err
	}
	request.Header.Set("User-Agent", "api-proxy-tool-version")
	// dist-tags 返回普通 JSON；install-v1 只用于包元数据，此处会被 registry 拒绝为 406。
	request.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: toolVersionHTTPTimeout}
	response, err := client.Do(request)
	if err != nil {
		return nil, 0, err
	}
	defer response.Body.Close()
	// 官方发行元数据与 npm dist-tags 都限制响应大小。
	body, err := httpclient.ReadLimitedBody(response.Body, response.ContentLength, 4<<20)
	if err != nil {
		return nil, response.StatusCode, err
	}
	return body, response.StatusCode, nil
}

// GetToolVersion 返回指定 CLI 工具的当前版本、最新版本与安装命令。
// force 为 true 时绕过 TTL；不支持的工具在执行探测前返回错误。
func GetToolVersion(ctx context.Context, tool string, force bool) (ToolVersionResult, error) {
	spec, ok := toolSpecs[tool]
	if !ok {
		return ToolVersionResult{}, fmt.Errorf("不支持的工具: %s", tool)
	}
	return getToolVersionResult(ctx, tool, spec, force), nil
}

// getToolVersionResult 检测入口：持锁查缓存，过期（或 force）则探测后更新。
// 探测使用脱离请求生命周期的独立 context：结果会写入全局缓存，若绑定到某个
// 请求的 context，该请求被取消（如用户关闭页面）会让注定失败的探测结果
// 污染缓存一小时。各探测函数自行施加超时。
func getToolVersionResult(_ context.Context, tool string, spec toolSpec, force bool) ToolVersionResult {
	state := getToolVersionState(tool)
	state.mu.Lock()
	defer state.mu.Unlock()

	now := time.Now()
	currentTTL, latestTTL := toolVersionCacheTTL, toolVersionCacheTTL
	if state.result.CurrentError != "" {
		currentTTL = toolVersionFailureCacheTTL
	}
	if state.result.LatestError != "" {
		latestTTL = toolVersionFailureCacheTTL
	}
	curValid := !force && !state.currentAt.IsZero() && now.Sub(state.currentAt) < currentTTL
	latValid := !force && !state.latestAt.IsZero() && now.Sub(state.latestAt) < latestTTL
	if curValid && latValid {
		return state.result
	}

	result := state.result
	result.Tool = tool
	result.DisplayName = spec.displayName
	result.InstallCmd = installCommandFor(spec)

	if !curValid {
		command := spec.command
		if command == "" {
			command = tool
		}
		result.Current, result.CurrentError = toolVersionProbeLocal(context.Background(), command)
		state.currentAt = time.Now()
	}
	if !latValid {
		if spec.latestVersion != nil {
			ctx, cancel := context.WithTimeout(context.Background(), toolVersionHTTPTimeout)
			result.Latest, result.LatestError = spec.latestVersion(ctx, toolVersionHTTPGet)
			cancel()
		} else {
			result.Latest, result.LatestError = fetchNpmLatestVersion(context.Background(), spec.npmPackage)
		}
		state.latestAt = time.Now()
	}
	result.DetectedAt = time.Now().UnixMilli()
	state.result = result
	return result
}

// Windows 的 npm 命令脚本需要经 cmd /c 执行。
func localToolCommand(ctx context.Context, executable string, args ...string) *exec.Cmd {
	if ext := strings.ToLower(filepath.Ext(executable)); ext == ".cmd" || ext == ".bat" {
		return exec.CommandContext(ctx, "cmd", append([]string{"/c", executable}, args...)...)
	}
	return exec.CommandContext(ctx, executable, args...)
}

// probeLocalToolVersion 运行 `{tool} --version` 并提取版本号。
// 返回 ("", "") 表示未安装。
// 包级变量 toolVersionProbeLocal 指向本函数，测试中可替换。
func probeLocalToolVersion(ctx context.Context, tool string) (string, string) {
	ctx, cancel := context.WithTimeout(ctx, toolVersionProbeTimeout)
	defer cancel()

	executable, err := exec.LookPath(tool)
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", "" // 未安装，不算错误
		}
		return "", fmt.Sprintf("查找 %s 可执行文件失败: %v", tool, err)
	}
	output, err := localToolCommand(ctx, executable, "--version").Output()
	if err != nil {
		return "", fmt.Sprintf("执行 %s --version 失败: %v", tool, err)
	}
	version := toolVersionRe.FindString(string(output))
	if version == "" {
		return "", fmt.Sprintf("无法从 %s --version 输出中解析版本号", tool)
	}
	return version, ""
}

// fetchNpmLatestVersion 查询 npm registry dist-tags 端点的 latest。
// `/-/package/{name}/dist-tags` 端点要求包名是单一路径段：scoped 包的 `/`
// 必须转义为 %2F（npm CLI 同样用 encodeURIComponent 编码；字面量斜杠会被
// registry 解析为多余路径段而 404）。url.PathEscape 恰好只转义 `/`，
// `@` 保持原样，registry 两种形式都接受。
func fetchNpmLatestVersion(ctx context.Context, pkg string) (string, string) {
	return fetchNpmLatestVersionUsing(ctx, pkg, toolVersionHTTPGet)
}

func fetchNpmLatestVersionUsing(ctx context.Context, pkg string, get func(context.Context, string) ([]byte, int, error)) (string, string) {
	url := fmt.Sprintf("https://registry.npmjs.org/-/package/%s/dist-tags", url.PathEscape(pkg))
	body, status, err := get(ctx, url)
	if err != nil {
		return "", fmt.Sprintf("查询 npm registry 失败: %v", err)
	}
	if status < 200 || status >= 300 {
		return "", fmt.Sprintf("查询 npm registry 失败: HTTP %d", status)
	}
	var distTags map[string]string
	if err := json.Unmarshal(body, &distTags); err != nil {
		return "", fmt.Sprintf("解析 npm dist-tags 响应失败: %v", err)
	}
	latest, ok := distTags["latest"]
	if !ok || strings.TrimSpace(latest) == "" {
		return "", "npm dist-tags 中缺少 latest"
	}
	if err := upstreamreq.ValidateDisguiseVersion(strings.TrimSpace(latest)); err != nil {
		return "", fmt.Sprintf("npm latest 版本无效: %v", err)
	}
	return strings.TrimSpace(latest), ""
}

// 官方发行版直接对应安装器，避免文档 changelog 发布滞后。
const antigravityReleaseURL = "https://api.github.com/repos/google-antigravity/antigravity-cli/releases/latest"

// fetchAntigravityLatestVersionUsing 与安装横幅、伪装自动同步共用同一官方来源。
func fetchAntigravityLatestVersionUsing(ctx context.Context, get func(context.Context, string) ([]byte, int, error)) (string, string) {
	body, status, err := get(ctx, antigravityReleaseURL)
	if err != nil {
		return "", fmt.Sprintf("查询 Antigravity 官方发行版失败: %v", err)
	}
	if status < 200 || status >= 300 {
		return "", fmt.Sprintf("查询 Antigravity 官方发行版失败: HTTP %d", status)
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return "", fmt.Sprintf("解析 Antigravity 官方发行版失败: %v", err)
	}
	latest := strings.TrimPrefix(strings.TrimSpace(release.Tag), "v")
	if release.Draft || release.Prerelease || latest == "" {
		return "", "Antigravity 官方发行版缺少稳定版本号"
	}
	if err := upstreamreq.ValidateDisguiseVersion(latest); err != nil {
		return "", fmt.Sprintf("Antigravity 官方版本号无效: %v", err)
	}
	return latest, ""
}

// installCommandFor 返回当前平台的安装命令。
func installCommandFor(spec toolSpec) string {
	if runtime.GOOS == "windows" {
		return spec.installWindows
	}
	return spec.installUnix
}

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
	ticker := time.NewTicker(time.Minute)
	lastSync := time.Now()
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
			if time.Since(lastSync) >= time.Duration(s.cfgManager.GetScheduleSettings().DisguiseSyncMinutes)*time.Minute {
				s.syncOnce(false, false)
				lastSync = time.Now()
			}
		}
	}
}

func (s *DisguiseSyncer) syncOnce(manual, refreshPrompt bool) {
	if s.ctx.Err() != nil {
		return
	}
	autoUpdate := s.cfgManager.GetDisguiseSettings().AutoUpdateFromRegistry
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
		kind        string
		ver, err    string
		failure     *string
		lastSuccess *int64
	}
	results := []fetchResult{
		{kind: "claude", failure: &s.status.ClaudeError, lastSuccess: &s.status.ClaudeLastSuccessAt},
		{kind: "codex", failure: &s.status.CodexError, lastSuccess: &s.status.CodexLastSuccessAt},
		{kind: "antigravity", failure: &s.status.AntigravityError, lastSuccess: &s.status.AntigravityLastSuccessAt},
		{kind: "opencode", failure: &s.status.OpenCodeError, lastSuccess: &s.status.OpenCodeLastSuccessAt},
	}
	var pending sync.WaitGroup
	for i := range results {
		pending.Go(func() {
			result := &results[i]
			result.ver, result.err = toolSpecs[result.kind].fetchLatest(ctx, s.registryGet)
		})
	}
	// HTTP 请求继承应用 context；等待全部结束，Stop 才能完整排空后台任务。
	pending.Wait()
	claude, codex, antigravity, opencode := results[0], results[1], results[2], results[3]
	upstreamreq.SetDisguiseLatestVersions(claude.ver, codex.ver, antigravity.ver, opencode.ver)
	now := time.Now().UnixMilli()
	s.mu.Lock()
	for _, result := range results {
		*result.failure = result.err
		if result.err == "" {
			*result.lastSuccess = now
		}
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
	version := upstreamreq.GetDisguiseVersionsSnapshot().EffectiveAntigravity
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
