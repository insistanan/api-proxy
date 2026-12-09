package clients

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"net/http"
	"net/url"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CLI 工具版本检测：为客户端配置页（GPT / Claude Code / OpenCode / pi / DSH）提供
// "当前版本 + npm 最新版本 + 安装命令"展示数据。
//
// 设计要点（参考 cc-switch 的实现并按本项目情况裁剪）：
//   - 当前版本：exec.LookPath 定位后跑 `{tool} --version`，正则提取版本号；
//     Windows 上 npm 全局安装的 CLI 是 .cmd/.bat 脚本，需经 cmd /c（同 codex_models.go）。
//     未找到命令视为"未安装"，不算错误。
//   - 最新版本：npm registry 轻量 dist-tags 端点，只拿 latest，不加载完整包文档。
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
	// npmPackage npm registry 包名，用于最新版本查询。
	npmPackage string
	// displayName 页面展示名。
	displayName string
	// installWindows Windows 安装命令。
	installWindows string
	// installUnix macOS / Linux 安装命令。
	installUnix string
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
	Latest       string `json:"latest"`       // npm latest 版本，空 = 未知
	LatestError  string `json:"latestError"`  // 最新版本查询失败原因
	InstallCmd   string `json:"installCmd"`   // 当前平台的安装命令
	// DetectedAt 结果生成时间（Unix 毫秒），前端可展示"检测于 xx:xx"。
	DetectedAt int64 `json:"detectedAt"`
}

// toolVersionState 单个工具的锁与缓存。
// current / latest 分别是"以 current 探测为准"和"以 latest 探测为准"的完整快照；
// 锁同时承担合并并发请求的职责——探测在锁内执行，排队者拿锁后复查缓存即可
// 拿到结果。两端探测独立过期，避免一端失败作废另一端的有效结果。
type toolVersionState struct {
	mu        sync.Mutex
	current   ToolVersionResult
	latest    ToolVersionResult
	currentAt time.Time
	latestAt  time.Time
	hasCur    bool
	hasLat    bool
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
	// 1 MiB 读取上限，dist-tags 响应仅几 KB。
	body, err := httpclient.ReadLimitedBody(response.Body, response.ContentLength, 1<<20)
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
	if state.current.CurrentError != "" {
		currentTTL = toolVersionFailureCacheTTL
	}
	if state.latest.LatestError != "" {
		latestTTL = toolVersionFailureCacheTTL
	}
	curValid := !force && state.hasCur && now.Sub(state.currentAt) < currentTTL
	latValid := !force && state.hasLat && now.Sub(state.latestAt) < latestTTL
	if curValid && latValid {
		return state.current
	}

	// 从仍有效的一端起步，保留其探测结果，只刷新失效端。
	// 单端有效时另一端必然在此刷新，写回后该快照即包含两端的最新结果。
	result := state.current
	if !curValid && latValid {
		result = state.latest
	}
	result.Tool = tool
	result.DisplayName = spec.displayName
	result.InstallCmd = installCommandFor(spec)

	if !curValid {
		result.Current, result.CurrentError = toolVersionProbeLocal(context.Background(), tool)
		state.currentAt = time.Now()
		state.hasCur = true
	}
	if !latValid {
		result.Latest, result.LatestError = fetchNpmLatestVersion(context.Background(), spec.npmPackage)
		state.latestAt = time.Now()
		state.hasLat = true
	}
	result.DetectedAt = time.Now().UnixMilli()
	state.current = result
	state.latest = result
	return result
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
	args := []string{"--version"}
	var cmd *exec.Cmd
	if ext := strings.ToLower(filepath.Ext(executable)); ext == ".cmd" || ext == ".bat" {
		// Windows 上 npm 全局安装的 CLI 是 .cmd/.bat 脚本，CreateProcess 无法直接
		// 执行，需经 cmd /c（同 codex_models.go 的做法）。
		cmd = exec.CommandContext(ctx, "cmd", append([]string{"/c", executable}, args...)...)
	} else {
		cmd = exec.CommandContext(ctx, executable, args...)
	}
	output, err := cmd.Output()
	if err != nil {
		return "", fmt.Sprintf("执行 %s --version 失败: %v", tool, err)
	}
	version := toolVersionRe.FindString(string(output))
	if version == "" {
		return "", fmt.Sprintf("无法从 %s --version 输出中解析版本号", tool)
	}
	return version, ""
}

// FetchNpmLatestVersion 查询 npm registry dist-tags 端点的 latest。
// 导出供后台自动同步伪装版本等模块调用。
func FetchNpmLatestVersion(ctx context.Context, pkg string) (string, string) {
	return fetchNpmLatestVersion(ctx, pkg)
}

// fetchNpmLatestVersion 查询 npm registry dist-tags 端点的 latest。
// `/-/package/{name}/dist-tags` 端点要求包名是单一路径段：scoped 包的 `/`
// 必须转义为 %2F（npm CLI 同样用 encodeURIComponent 编码；字面量斜杠会被
// registry 解析为多余路径段而 404）。url.PathEscape 恰好只转义 `/`，
// `@` 保持原样，registry 两种形式都接受。
func fetchNpmLatestVersion(ctx context.Context, pkg string) (string, string) {
	return FetchNpmLatestVersionUsing(ctx, pkg, toolVersionHTTPGet)
}

func FetchNpmLatestVersionUsing(ctx context.Context, pkg string, get func(context.Context, string) ([]byte, int, error)) (string, string) {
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

// antigravityChangelogURL 是 Antigravity 官方 changelog 页面。
// 短地址 /changelog?app=... 会经 JS/meta 重定向到 /docs/changelog?app=...，直接请求后者。
// 页面为服务端渲染的静态 HTML，CLI 版本以锚点 #rel-cli-X.Y.Z 形式出现。
const antigravityChangelogURL = "https://antigravity.google/docs/changelog?app=antigravity-cli"

// antigravityCLIAnchorRe 匹配 changelog 页中的 CLI 版本锚点（导航与正文标题都会出现）。
var antigravityCLIAnchorRe = regexp.MustCompile(`#rel-cli-(\d+\.\d+\.\d+)`)

// FetchAntigravityLatestVersionUsing 从 Antigravity 官方 changelog 解析 CLI 最新版本。
// Antigravity 不在 npm 分发，这是唯一公开的版本来源。取全部锚点中最高的版本号，
// 避免依赖页面排序；版本号需通过伪装版本校验。返回 (version, errMessage)，
// 与 FetchNpmLatestVersionUsing 保持一致。
func FetchAntigravityLatestVersionUsing(ctx context.Context, get func(context.Context, string) ([]byte, int, error)) (string, string) {
	body, status, err := get(ctx, antigravityChangelogURL)
	if err != nil {
		return "", fmt.Sprintf("查询 Antigravity changelog 失败: %v", err)
	}
	if status < 200 || status >= 300 {
		return "", fmt.Sprintf("查询 Antigravity changelog 失败: HTTP %d", status)
	}
	latest := ""
	for _, match := range antigravityCLIAnchorRe.FindAllStringSubmatch(string(body), -1) {
		version := match[1]
		if upstreamreq.ValidateDisguiseVersion(version) != nil {
			continue
		}
		if latest == "" || compareSemanticVersion(version, latest) > 0 {
			latest = version
		}
	}
	if latest == "" {
		return "", "changelog 页面中未找到 CLI 版本锚点"
	}
	return latest, ""
}

// compareSemanticVersion 按数值逐段比较点分版本号，段数不足或非法段按 0 处理。
// 返回 1/0/-1 分别表示 a 大于/等于/小于 b。
func compareSemanticVersion(a, b string) int {
	partsA := strings.Split(a, ".")
	partsB := strings.Split(b, ".")
	for i := 0; i < len(partsA) || i < len(partsB); i++ {
		numA, numB := 0, 0
		if i < len(partsA) {
			if parsed, err := strconv.Atoi(partsA[i]); err == nil {
				numA = parsed
			}
		}
		if i < len(partsB) {
			if parsed, err := strconv.Atoi(partsB[i]); err == nil {
				numB = parsed
			}
		}
		if numA != numB {
			if numA > numB {
				return 1
			}
			return -1
		}
	}
	return 0
}

// installCommandFor 返回当前平台的安装命令。
func installCommandFor(spec toolSpec) string {
	if runtime.GOOS == "windows" {
		return spec.installWindows
	}
	return spec.installUnix
}
