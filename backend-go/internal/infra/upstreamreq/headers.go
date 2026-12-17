package upstreamreq

import (
	"fmt"
	"net/http"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"
)

const (
	// 伪装版本默认值：与真实客户端版本对齐。
	defaultClaudeCodeDisguiseVersion = "2.1.238"
	defaultCodexDisguiseVersion      = "0.150.1"
	// 远程版本未知时使用内置版本。
	defaultAntigravityDisguiseVersion = "1.5.21"
	defaultOpenCodeDisguiseVersion    = "2.4.3"

	// Anthropic SDK 版本 / Node 运行时版本（Claude Code 伪装的 X-Stainless-* 头）。
	claudeDisguiseSDKPackageVersion = "0.124.0"
	claudeDisguiseSDKRuntimeVersion = "v24.3.0"
)

var (
	disguiseMu                 sync.RWMutex
	customClaudeCodeVersion    string
	customCodexVersion         string
	customAntigravityVersion   string
	customOpenCodeVersion      string
	latestNpmClaudeCodeVersion string
	latestNpmCodexVersion      string
	latestNpmOpenCodeVersion   string
	// latestReleaseAntigravityVersion 从官方发行版检测到的 CLI 最新版本。
	latestReleaseAntigravityVersion string
	disguiseAutoUpdate              bool
)

var disguiseVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)

// ValidateDisguiseVersion 拒绝不能安全写入请求头的版本，空值表示未指定。
func ValidateDisguiseVersion(version string) error {
	if version != "" && (len(version) > 64 || !disguiseVersionPattern.MatchString(version)) {
		return fmt.Errorf("伪装版本必须为版本号，例如 2.1.238 或 0.150.1-beta.1")
	}
	return nil
}

// SetDisguiseSettings 只发布本地设置，后台查询不得写回自定义版本。
func SetDisguiseSettings(claudeVer, codexVer, antigravityVer, opencodeVer string, autoUpdate bool) {
	disguiseMu.Lock()
	defer disguiseMu.Unlock()
	customClaudeCodeVersion = strings.TrimSpace(claudeVer)
	customCodexVersion = strings.TrimSpace(codexVer)
	customAntigravityVersion = strings.TrimSpace(antigravityVer)
	customOpenCodeVersion = strings.TrimSpace(opencodeVer)
	disguiseAutoUpdate = autoUpdate
}

// SetDisguiseLatestVersions 仅更新查询成功的缓存；失败保留上次成功值。
func SetDisguiseLatestVersions(latestClaude, latestCodex, latestAntigravity, latestOpenCode string) {
	disguiseMu.Lock()
	defer disguiseMu.Unlock()
	if strings.TrimSpace(latestClaude) != "" {
		latestNpmClaudeCodeVersion = strings.TrimSpace(latestClaude)
	}
	if strings.TrimSpace(latestCodex) != "" {
		latestNpmCodexVersion = strings.TrimSpace(latestCodex)
	}
	if strings.TrimSpace(latestAntigravity) != "" {
		latestReleaseAntigravityVersion = strings.TrimSpace(latestAntigravity)
	}
	if strings.TrimSpace(latestOpenCode) != "" {
		latestNpmOpenCodeVersion = strings.TrimSpace(latestOpenCode)
	}
}

// DisguiseVersionsSnapshot 是一次读锁下捕获的客户端伪装生效版本与最新检测版本快照。
type DisguiseVersionsSnapshot struct {
	EffectiveClaude      string
	EffectiveCodex       string
	EffectiveAntigravity string
	EffectiveOpenCode    string
	LatestClaude         string
	LatestCodex          string
	LatestAntigravity    string
	LatestOpenCode       string
}

// GetDisguiseVersionsSnapshot 在单次读锁下返回所有客户端的生效版本和最新检测版本。
// Antigravity 版本来自官方发行版且高于内置版本时才采用，其余客户端来自 npm。
func GetDisguiseVersionsSnapshot() DisguiseVersionsSnapshot {
	disguiseMu.RLock()
	defer disguiseMu.RUnlock()

	effectiveAntigravity := customAntigravityVersion
	if effectiveAntigravity == "" {
		effectiveAntigravity = defaultAntigravityDisguiseVersion
		// 稳定版公开发布可能滞后于真实客户端的灰度版本，只在检测值更高时采用，
		// 避免把版本号降级到比实际流量更旧。
		if disguiseAutoUpdate && versionNewer(latestReleaseAntigravityVersion, effectiveAntigravity) {
			effectiveAntigravity = latestReleaseAntigravityVersion
		}
	}

	return DisguiseVersionsSnapshot{
		EffectiveClaude:      effectiveNpmVersion(customClaudeCodeVersion, latestNpmClaudeCodeVersion, defaultClaudeCodeDisguiseVersion),
		EffectiveCodex:       effectiveNpmVersion(customCodexVersion, latestNpmCodexVersion, defaultCodexDisguiseVersion),
		EffectiveAntigravity: effectiveAntigravity,
		EffectiveOpenCode:    effectiveNpmVersion(customOpenCodeVersion, latestNpmOpenCodeVersion, defaultOpenCodeDisguiseVersion),
		LatestClaude:         latestNpmClaudeCodeVersion,
		LatestCodex:          latestNpmCodexVersion,
		LatestAntigravity:    latestReleaseAntigravityVersion,
		LatestOpenCode:       latestNpmOpenCodeVersion,
	}
}

// 调用方持有 disguiseMu，确保自定义版本、远程版本与开关来自同一快照。
func effectiveNpmVersion(custom, latest, builtin string) string {
	if custom != "" {
		return custom
	}
	if disguiseAutoUpdate && latest != "" {
		return latest
	}
	return builtin
}

// versionNewer 判断点分版本号 a 是否严格大于 b；非法格式视为不更新。
func versionNewer(candidate, baseline string) bool {
	if strings.TrimSpace(candidate) == "" {
		return false
	}
	// candidate 已经过 ValidateDisguiseVersion 校验，baseline 为内置常量，
	// 解析失败只可能来自异常数据，按"不更新"处理。
	partsC := strings.Split(candidate, ".")
	partsB := strings.Split(baseline, ".")
	for i := 0; i < len(partsC) || i < len(partsB); i++ {
		numC, numB := 0, 0
		if i < len(partsC) {
			parsed, err := strconv.Atoi(partsC[i])
			if err != nil {
				return false
			}
			numC = parsed
		}
		if i < len(partsB) {
			parsed, err := strconv.Atoi(partsB[i])
			if err != nil {
				return false
			}
			numB = parsed
		}
		if numC != numB {
			return numC > numB
		}
	}
	return false
}

// claudeCodeDisguiseVersion 返回 Claude Code 伪装版本号：
// 优先取自定义版本，开启自动跟随时才取 npm 最新版本，最后使用内置默认值。
func claudeCodeDisguiseVersion() string {
	return GetDisguiseVersionsSnapshot().EffectiveClaude
}

// codexDisguiseVersion 返回 Codex CLI 伪装版本号：
// 优先取自定义版本，开启自动跟随时才取 npm 最新版本，最后使用内置默认值。
func codexDisguiseVersion() string {
	return GetDisguiseVersionsSnapshot().EffectiveCodex
}

// antigravityDisguiseVersion 返回 Antigravity 伪装版本号：自定义优先，
// 开启自动跟随时取官方发行版（仅当高于内置默认），否则内置默认。
func antigravityDisguiseVersion() string {
	return GetDisguiseVersionsSnapshot().EffectiveAntigravity
}

// openCodeDisguiseVersion 返回 OpenCode 伪装版本号：自定义优先，再跟随 npm 或内置默认。
func openCodeDisguiseVersion() string {
	return GetDisguiseVersionsSnapshot().EffectiveOpenCode
}

// PrepareUpstreamHeadersFromHeader 以显式请求头准备上游请求头
// （providers 的显式输入构造路径不经 gin context）。
// 未知业务头保留，浏览器凭据、逐跳头、代理控制头和来源信息在此统一清除。
func PrepareUpstreamHeadersFromHeader(source http.Header, targetHost string) http.Header {
	var headers http.Header
	if source != nil {
		headers = source.Clone()
	} else {
		headers = make(http.Header)
	}
	return PrepareUpstreamHeadersInPlace(headers, targetHost)
}

// PrepareUpstreamHeadersInPlace 原地清理已是独立副本的上游请求头，避免再次 Clone。
func PrepareUpstreamHeadersInPlace(headers http.Header, targetHost string) http.Header {
	if headers == nil {
		headers = make(http.Header)
	}
	// Connection 可以点名额外的逐跳头，必须先解析再删除自身。
	for key, values := range headers {
		if len(key) == len("Connection") && strings.EqualFold(key, "Connection") {
			for _, value := range values {
				for name := range strings.SplitSeq(value, ",") {
					if trimmed := strings.TrimSpace(name); trimmed != "" {
						headers.Del(trimmed)
					}
				}
			}
		}
	}
	for key := range headers {
		if isStrippedUpstreamHeader(key) {
			delete(headers, key)
		}
	}

	// 设置正确的Host头部
	headers.Set("Host", targetHost)
	return headers
}

func isStrippedUpstreamHeader(key string) bool {
	switch len(key) {
	case 2:
		return strings.EqualFold(key, "Te")
	case 6:
		return strings.EqualFold(key, "Cookie") || strings.EqualFold(key, "Origin")
	case 7:
		return strings.EqualFold(key, "Referer") || strings.EqualFold(key, "Trailer") || strings.EqualFold(key, "Upgrade")
	case 9:
		return strings.EqualFold(key, "Forwarded") || strings.EqualFold(key, "X-Real-Ip")
	case 10:
		return strings.EqualFold(key, "Connection") || strings.EqualFold(key, "Keep-Alive")
	case 11:
		return strings.EqualFold(key, "X-Proxy-Key") || strings.EqualFold(key, "X-Forwarded") || strings.EqualFold(key, "X-Client-Ip")
	case 14:
		return strings.EqualFold(key, "Content-Length") || strings.EqualFold(key, "True-Client-Ip")
	case 15:
		return strings.EqualFold(key, "X-Channel-Index") || strings.EqualFold(key, "X-Proxy-Purpose") ||
			strings.EqualFold(key, "X-Forwarded-For") || strings.EqualFold(key, "Accept-Encoding")
	case 16:
		return strings.EqualFold(key, "X-Target-Channel") || strings.EqualFold(key, "X-Forwarded-Host") ||
			strings.EqualFold(key, "Cf-Connecting-Ip")
	case 17:
		return strings.EqualFold(key, "Transfer-Encoding") || strings.EqualFold(key, "X-Forwarded-Proto")
	case 18:
		return strings.EqualFold(key, "Proxy-Authenticate")
	case 19:
		return strings.EqualFold(key, "Proxy-Authorization") || strings.EqualFold(key, "X-Proxy-Test-Effort")
	default:
		return false
	}
}

// SetAuthenticationHeader 设置认证头部（根据密钥格式智能选择）
func SetAuthenticationHeader(headers http.Header, apiKey string) {
	// 移除旧的认证头
	headers.Del("authorization")
	headers.Del("x-api-key")
	headers.Del("x-goog-api-key")

	// 匿名上游不发送空 Bearer，也不能保留客户端访问网关的凭据。
	if apiKey == "" {
		return
	}

	// Claude 官方密钥格式（sk-ant-api03-xxx）使用 x-api-key
	// 符合 Claude API 官方推荐的认证方式
	// 已有订阅访问令牌使用 Bearer，不能因同属 sk-ant 前缀而误当作 API Key。
	if strings.HasPrefix(apiKey, "sk-ant-") && !strings.HasPrefix(apiKey, "sk-ant-oat") {
		headers.Set("x-api-key", apiKey)
	} else {
		// 其他格式密钥使用 Authorization: Bearer
		// 适用于 OpenAI、自定义密钥等
		headers.Set("Authorization", "Bearer "+apiKey)
	}
}

// SetGeminiAuthenticationHeader 设置Gemini认证头部
func SetGeminiAuthenticationHeader(headers http.Header, apiKey string) {
	headers.Del("authorization")
	headers.Del("x-api-key")
	headers.Set("x-goog-api-key", apiKey)
}

// StripEntityHeadersForRebuiltBody 移除在解压或重建响应体后会失真的实体头部。
func StripEntityHeadersForRebuiltBody(headers http.Header) {
	if headers == nil {
		return
	}
	headers.Del("Content-Encoding")
	headers.Del("Content-Length")
	headers.Del("Transfer-Encoding")
}

// ForwardResponseHeaders 转发上游响应头到客户端
// 默认响应体已被解压（或重建），剥除 content-encoding 等实体头
func ForwardResponseHeaders(upstreamHeaders http.Header, clientWriter http.ResponseWriter) {
	ForwardResponseHeadersEx(upstreamHeaders, clientWriter, true)
}

// ForwardResponseHeadersEx 转发上游响应头到客户端，可显式指定响应体是否已被解码。
// bodyDecoded 为 true 时剥除 content-encoding（因为 body 已经变为明文）；
// bodyDecoded 为 false 时保留 content-encoding（透传模式，由客户端自行解压）。
func ForwardResponseHeadersEx(upstreamHeaders http.Header, clientWriter http.ResponseWriter, bodyDecoded bool) {
	// 不应转发的头部列表（由框架或代理层自动处理）。
	// 上游 CORS 必须丢掉：网关自己的 CORS 中间件已经写好浏览器可见的来源，
	// 而部分图片上游会同时返回 Allow-Origin: * 与 Allow-Credentials: true。
	// Header.Add 会把两套头叠在一起，浏览器随即拒绝响应并断开连接；
	// 此时上游通常已经完成生图并扣费。
	dst := clientWriter.Header()
	for key, values := range upstreamHeaders {
		if shouldSkipResponseHeader(key, bodyDecoded) {
			continue
		}
		for _, value := range values {
			dst.Add(key, value)
		}
	}
}

func shouldSkipResponseHeader(key string, bodyDecoded bool) bool {
	switch len(key) {
	case 2:
		return strings.EqualFold(key, "te")
	case 7:
		return strings.EqualFold(key, "trailer") || strings.EqualFold(key, "upgrade")
	case 10:
		return strings.EqualFold(key, "connection") || strings.EqualFold(key, "keep-alive")
	case 14:
		return strings.EqualFold(key, "content-length")
	case 16:
		return bodyDecoded && strings.EqualFold(key, "content-encoding")
	case 17:
		return strings.EqualFold(key, "transfer-encoding")
	case 18:
		return strings.EqualFold(key, "proxy-authenticate")
	case 19:
		return strings.EqualFold(key, "proxy-authorization")
	case 21:
		return strings.EqualFold(key, "x-admin-auth-verified")
	case 22:
		return strings.EqualFold(key, "access-control-max-age")
	case 27:
		return strings.EqualFold(key, "access-control-allow-origin")
	case 28:
		return strings.EqualFold(key, "access-control-allow-headers") || strings.EqualFold(key, "access-control-allow-methods")
	case 29:
		return strings.EqualFold(key, "access-control-expose-headers")
	case 32:
		return strings.EqualFold(key, "access-control-allow-credentials")
	case 36:
		return strings.EqualFold(key, "access-control-allow-private-network")
	default:
		return false
	}
}

// ApplyCodexDisguise 规范化发往上游的 Codex 身份头，并保留已有会话与追踪字段。
// 开启伪装时无条件用统一 User-Agent 覆盖，避免 Cursor 等客户端自带的旧版本
// UA（如 codex_cli_rs/0.133.0）被透传，导致上游按 UA 版本号误判"需要更新客户端"。
func ApplyCodexDisguise(headers http.Header, stream bool) {
	version := codexDisguiseVersion()
	headers.Set("User-Agent", codexUserAgentForVersion(version))
	if headers.Get("originator") == "" {
		headers.Set("originator", "codex_cli_rs")
	}
	// 与覆盖后的 User-Agent 使用同一版本，避免旧客户端的 version 头残留。
	headers.Set("version", version)

	if headers.Get("session_id") == "" {
		headers.Set("session_id", fallbackDisguiseSessionID)
	}

	// X-Codex-Installation-Id: 客户端安装 ID（如果没有则生成一个）
	if headers.Get("X-Codex-Installation-Id") == "" {
		headers.Set("X-Codex-Installation-Id", disguiseInstallationID)
	}

	// X-Codex-Window-Id: 编辑器窗口 ID（如果没有则使用默认值）
	if headers.Get("X-Codex-Window-Id") == "" {
		headers.Set("X-Codex-Window-Id", disguiseInstallationID)
	}

	// X-Request-Id: 请求追踪 ID（如果没有则生成）
	if headers.Get("X-Request-Id") == "" && headers.Get("X-Oai-Request-Id") == "" {
		headers.Set("X-Request-Id", uuid.NewString())
	}

	if stream && headers.Get("Accept") == "" {
		headers.Set("Accept", "text/event-stream")
	}
}

// ApplyClaudeCodeDisguise 为非 Claude Code 客户端规范化身份头，并保留已有会话与能力字段。
// anthropic-beta 与客户端已有值合并，不丢弃网关不认识的 beta。
func ApplyClaudeCodeDisguise(headers http.Header, stream bool) {
	isClaudeCodeClient := isClaudeCodeUserAgent(headers.Get("User-Agent"))
	if !isClaudeCodeClient {
		headers.Set("User-Agent", "claude-cli/"+claudeCodeDisguiseVersion()+" (external, cli)")
	}

	// X-App 和 Beta 集合是严格 Claude Code 网关识别客户端的必要信号。
	headers.Set("X-App", "cli")
	headers.Set("Anthropic-Beta", mergeClaudeCodeBetaHeaders(headers.Values("Anthropic-Beta")))
	headers.Set("Anthropic-Dangerous-Direct-Browser-Access", "true")

	// X-Claude-Code-Session-Id: 会话 ID（如果没有则生成）
	if headers.Get("X-Claude-Code-Session-Id") == "" {
		headers.Set("X-Claude-Code-Session-Id", fallbackDisguiseSessionID)
	}

	// 真实 Claude Code 只补缺失字段；其他客户端覆盖 SDK 身份，避免残留冲突指纹。
	for _, header := range []struct{ name, value string }{
		{"X-Stainless-Lang", "js"},
		{"X-Stainless-Package-Version", claudeDisguiseSDKPackageVersion},
		{"X-Stainless-Runtime", "node"},
		{"X-Stainless-Runtime-Version", claudeDisguiseSDKRuntimeVersion},
		{"X-Stainless-Os", stainlessOS()},
		{"X-Stainless-Arch", stainlessArch()},
		{"X-Stainless-Retry-Count", "0"},
		{"X-Stainless-Timeout", "600"},
	} {
		if !isClaudeCodeClient || headers.Get(header.name) == "" {
			headers.Set(header.name, header.value)
		}
	}

	// anthropic-version: API 版本
	if headers.Get("anthropic-version") == "" {
		headers.Set("anthropic-version", "2023-06-01")
	}
	if headers.Get("Accept") == "" {
		headers.Set("Accept", acceptHeaderForStream(stream))
	}
}

// ApplyAntigravityDisguise 以 Antigravity CLI 的身份重写上游请求头。
func ApplyAntigravityDisguise(headers http.Header, stream bool) {
	applyAntigravityHeaders(headers, stream, antigravityDisguiseVersion())
}

func applyAntigravityHeaders(headers http.Header, stream bool, version string) {
	headers.Set("User-Agent", antigravityUserAgent(version))
	stripForeignClientIdentityHeaders(headers, IdentityKindAntigravity)
	headers.Set("Accept", acceptHeaderForStream(stream))
}

// FinalizeAntigravityHeaders 使用正文构建时的版本和最终流式模式，不从客户端 UA 推断版本。
func FinalizeAntigravityHeaders(req *http.Request, stream bool) {
	version := AntigravityVersionFromContext(req.Context())
	if version.value == "" {
		// 只有请求头的辅助调用没有正文快照。
		ApplyAntigravityDisguise(req.Header, stream)
		return
	}
	applyAntigravityHeaders(req.Header, stream, version.value)
}

// ApplyOpenCodeDisguise 以 OpenCode 的身份重写上游请求头。
// OpenCode 身份只改 UA 与身份头，不改请求体。
func ApplyOpenCodeDisguise(headers http.Header, stream bool) {
	headers.Set("User-Agent", "opencode/"+openCodeDisguiseVersion())
	stripForeignClientIdentityHeaders(headers, IdentityKindOpenCode)
	headers.Set("Accept", acceptHeaderForStream(stream))
}

// stripForeignClientIdentityHeaders 删除与目标身份无关的客户端身份头，
// 认证头由调用方在身份处理之后按上游重新设置。
func stripForeignClientIdentityHeaders(headers http.Header, keepIdentity string) {
	for name := range headers {
		lower := strings.ToLower(name)
		isClaudeIdentity := strings.HasPrefix(lower, "x-claude-code-") || strings.HasPrefix(lower, "x-stainless-") || lower == "x-app" || lower == "anthropic-dangerous-direct-browser-access"
		isCodexIdentity := strings.HasPrefix(lower, "x-codex-") || lower == "originator" || lower == "version" || lower == "session_id" || lower == "openai-beta"
		isAntigravityIdentity := strings.HasPrefix(lower, "x-antigravity-")
		isOpenCodeIdentity := strings.HasPrefix(lower, "x-opencode-")
		switch keepIdentity {
		case IdentityKindClaude:
			if isCodexIdentity || isAntigravityIdentity || isOpenCodeIdentity {
				headers.Del(name)
			}
		case IdentityKindCodex:
			if isClaudeIdentity || isAntigravityIdentity || isOpenCodeIdentity {
				headers.Del(name)
			}
		case IdentityKindAntigravity:
			if isClaudeIdentity || isCodexIdentity || isOpenCodeIdentity {
				headers.Del(name)
			}
		case IdentityKindOpenCode:
			if isClaudeIdentity || isCodexIdentity || isAntigravityIdentity {
				headers.Del(name)
			}
		}
	}
}

func acceptHeaderForStream(stream bool) string {
	if stream {
		return "text/event-stream"
	}
	return "application/json"
}

func antigravityUserAgent(version string) string {
	osType, arch := "linux", "amd64"
	switch runtime.GOOS {
	case "darwin":
		osType = "darwin"
	case "windows":
		osType = "windows"
	}
	switch runtime.GOARCH {
	case "arm64":
		arch = "arm64"
	case "386":
		arch = "386"
	}
	return "antigravity/cli/" + version +
		" (aidev_client; os_type=" + osType + "; arch=" + arch + "; cl=1033148117; auth_method=consumer)"
}

func codexUserAgentForVersion(version string) string {
	switch runtime.GOOS {
	case "darwin":
		return "codex_cli_rs/" + version + " (Mac OS; " + runtime.GOARCH + ") " + codexTargetTriple()
	case "windows":
		return "codex_cli_rs/" + version + " (Windows; " + runtime.GOARCH + ") " + codexTargetTriple()
	default:
		return "codex_cli_rs/" + version + " (Linux; " + runtime.GOARCH + ") " + codexTargetTriple()
	}
}

func codexTargetTriple() string {
	arch := "x86_64"
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	switch runtime.GOOS {
	case "darwin":
		return arch + "-apple-darwin"
	case "windows":
		return arch + "-pc-windows-msvc"
	default:
		return arch + "-unknown-linux-gnu"
	}
}

func stainlessOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "MacOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	default:
		return "Unknown"
	}
}

func stainlessArch() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "arm64":
		return "arm64"
	default:
		return runtime.GOARCH
	}
}
