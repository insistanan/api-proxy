package modelcatalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
)

const (
	// azureModelsAPIVersion is a widely accepted Azure OpenAI query version for list models.
	azureModelsAPIVersion = "2024-06-01"
	// maxModelListPages caps pagination loops against misbehaving upstreams.
	maxModelListPages     = 20
	maxModelListBodyBytes = 8 << 20
	// maxDiscoveryErrorParts bounds the aggregated 404/405 report.
	maxDiscoveryErrorParts = 8
)

// knownCompatSuffixes 是「协议网关挂在兼容子路径上」的常见后缀。
// 命中时说明用户把兼容入口当成了 baseURL，模型列表通常位于剥离后缀后的根路径；
// 按长度降序排列，保证 /api/anthropic 先于 /anthropic 命中。
var knownCompatSuffixes = []string{
	"/api/claudecode",
	"/api/anthropic",
	"/apps/anthropic",
	"/api/coding",
	"/claudecode",
	"/anthropic",
	"/step_plan",
	"/coding",
	"/claude",
}

// discoveryAttempt 是一次具体的模型目录请求：URL、协议方法与鉴权方式均已确定。
type discoveryAttempt struct {
	Method    string
	URL       string
	AuthStyle string
}

func orderedDiscoveryMethods(serviceType string) []string {
	switch strings.ToLower(strings.TrimSpace(serviceType)) {
	case "claude", "anthropic":
		// 官方 /v1/models 之外，Anthropic 兼容入口也可能把目录挂在根 /models。
		return []string{"anthropic", "anthropic-root"}
	case "gemini":
		return []string{"gemini"}
	case "ollama":
		return []string{"ollama"}
	case "azure":
		return []string{"azure"}
	case "openai", "responses", "chat", "images", "embeddings", "decisions":
		return []string{"openai-v1", "openai-root"}
	default:
		return nil
	}
}

// discoveryCandidate 是一个候选服务根地址。OpenAICompatible 表示该根是
// OpenAI 兼容入口（例如百炼 /compatible-mode），必须用 Bearer 头并按 OpenAI 目录解析。
type discoveryCandidate struct {
	Base             string
	OpenAICompatible bool
}

// discoveryCandidateBases 展开渠道地址为候选根地址：原始 baseURL 优先，
// 命中 Anthropic 兼容子路径时再追加剥离后的服务根，百炼另加 compatible-mode。
func discoveryCandidateBases(serviceType, baseURL string) []discoveryCandidate {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil
	}
	// "#" 表示地址已完整；候选必须保留该语义，交给 URL 构造函数处理。
	skipVersionPrefix := strings.HasSuffix(trimmed, "#")
	core := strings.TrimSuffix(trimmed, "#")
	candidates := []discoveryCandidate{{Base: trimmed}}
	if skipVersionPrefix || !supportsCompatSuffixFallback(serviceType) {
		return candidates
	}
	// 内置预设常用完整地址 .../anthropic/v1/messages，兼容后缀在版本段之前。
	base := strings.TrimSuffix(stripAccidentalAPIPath(core), "/v1")
	root, ok := stripCompatSuffix(base)
	if !ok || !strings.Contains(root, "://") {
		return candidates
	}
	candidates = append(candidates, discoveryCandidate{Base: root})
	if strings.HasSuffix(strings.ToLower(base), "/apps/anthropic") {
		// 百炼 / 千问 Token Plan 的 /apps/anthropic 不提供模型目录，
		// 目录只在 OpenAI 兼容路径下，且鉴权与解析都不同。
		candidates = append(candidates, discoveryCandidate{Base: root + "/compatible-mode/v1", OpenAICompatible: true})
	}
	return dedupeCandidates(candidates)
}

func dedupeCandidates(values []discoveryCandidate) []discoveryCandidate {
	unique := make([]discoveryCandidate, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		key := value.Base + "|" + strconv.FormatBool(value.OpenAICompatible)
		if value.Base == "" || seen[key] {
			continue
		}
		seen[key] = true
		unique = append(unique, value)
	}
	return unique
}

// supportsCompatSuffixFallback 只对 Anthropic 与 OpenAI 系协议剥离兼容子路径；
// 已知后缀是「协议挂在子路径上」的入口形态，原始地址始终优先尝试，
// 只有它 404/405 时才会用到剥离后的候选。
func supportsCompatSuffixFallback(serviceType string) bool {
	switch strings.ToLower(strings.TrimSpace(serviceType)) {
	case "claude", "anthropic", "openai", "responses", "chat", "images", "embeddings", "decisions":
		return true
	default:
		return false
	}
}

// stripCompatSuffix 剥离已知兼容子路径后缀；knownCompatSuffixes 按长度降序，
// 保证 /api/anthropic 先于 /anthropic 命中。
func stripCompatSuffix(baseURL string) (string, bool) {
	lower := strings.ToLower(baseURL)
	for _, suffix := range knownCompatSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return strings.TrimRight(baseURL[:len(baseURL)-len(suffix)], "/"), true
		}
	}
	return "", false
}

// 这些 Messages 入口另有同源的 OpenAI 模型目录。只改路径，不改变请求的主机或端口。
var vendorModelPaths = map[string]string{
	"api.ppio.com/anthropic":                     "/openai/v1/models",
	"api.novita.ai/anthropic":                    "/openai/v1/models",
	"api.jiekou.ai/anthropic":                    "/openai/v1/models",
	"api.lkeap.cloud.tencent.com/plan/anthropic": "/plan/v3/models",
	"dashscope.aliyuncs.com/apps/anthropic":      "/compatible-mode/v1/models",
	"open.bigmodel.cn/api/anthropic":             "/api/paas/v4/models",
	"ark.cn-beijing.volces.com/api/compatible":   "/api/v3/models",
	"api.deepseek.com":                           "/models",
	"api.deepseek.com/anthropic":                 "/models",
	"ai-gateway.vercel.sh/claude-code":           "/coding-agent/v1/models",
}

func preferredModelsURL(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || strings.HasSuffix(base, "#") {
		return ""
	}
	path := stripAccidentalAPIPath(strings.TrimRight(u.Path, "/"))
	path = strings.TrimSuffix(path, "/v1")
	preferred := vendorModelPaths[strings.ToLower(u.Hostname())+path]
	if preferred == "" {
		return ""
	}
	u.Path, u.RawPath = preferred, ""
	return u.String()
}

// discoveryAttempts 按优先级展开某个 baseURL 的全部候选端点，URL 相同即去重。
func discoveryAttempts(serviceType, baseURL string) ([]discoveryAttempt, error) {
	methods := orderedDiscoveryMethods(serviceType)
	if len(methods) == 0 {
		return nil, fmt.Errorf("不支持的模型发现协议 %q", serviceType)
	}
	attempts := make([]discoveryAttempt, 0, len(methods)*3)
	seen := make(map[string]bool)
	base, query, _ := strings.Cut(strings.TrimSpace(baseURL), "?")
	if strings.HasSuffix(query, "#") {
		base += "#"
		query = strings.TrimSuffix(query, "#")
	}
	add := func(method, address, auth string) {
		if address == "" {
			return
		}
		if query != "" {
			separator := "?"
			if strings.Contains(address, "?") {
				separator = "&"
			}
			address += separator + query
		}
		if seen[address] {
			return
		}
		seen[address] = true
		attempts = append(attempts, discoveryAttempt{Method: method, URL: address, AuthStyle: auth})
	}
	if supportsCompatSuffixFallback(serviceType) {
		add("openai-v1", preferredModelsURL(base), "bearer")
	}
	for _, candidate := range discoveryCandidateBases(serviceType, base) {
		// OpenAI 兼容入口必须换成 OpenAI 方法，否则 Anthropic 鉴权与解析都会错。
		candidateMethods := methods
		if candidate.OpenAICompatible {
			candidateMethods = []string{"openai-v1"}
		}
		for _, method := range candidateMethods {
			reqURL, err := modelsURLFor(method, candidate.Base)
			if err != nil {
				return nil, err
			}
			add(method, reqURL, authStyleForMethod(method))
		}
	}
	return attempts, nil
}

func authStyleForMethod(method string) string {
	switch method {
	case "azure":
		return "azure"
	case "anthropic", "anthropic-root":
		return "anthropic"
	case "gemini":
		return "gemini"
	case "openai-v1", "openai-root":
		// 与真实 OpenAI 系转发共用 SetAuthenticationHeader，发现阶段不能比对话
		// 请求更严格或更宽松，否则会出现「能对话但探测 401」。
		return "auto"
	default:
		return "bearer"
	}
}

func modelsURLFor(method, baseURL string) (string, error) {
	switch method {
	case "anthropic":
		return appendQuery(buildVersionedModelsURL(baseURL), url.Values{"limit": {"1000"}}), nil
	case "anthropic-root":
		// 兼容入口的根 /models 只做单页探测。地址本身已带版本段（/v1、/v4）或
		// 以 "#" 声明为完整地址时，版本化候选与根候选是同一路径，无需重复请求。
		normalized, skipVersionPrefix := normalizeBaseURL(baseURL)
		if skipVersionPrefix || versionSuffixPattern.MatchString(normalized) {
			return "", nil
		}
		return buildRootModelsURL(baseURL), nil
	case "gemini":
		return appendQuery(buildGeminiModelsURL(baseURL), url.Values{"pageSize": {"100"}}), nil
	case "ollama":
		return buildOllamaTagsURL(baseURL), nil
	case "azure":
		return buildAzureModelsURL(baseURL), nil
	case "openai-v1":
		return buildVersionedModelsURL(baseURL), nil
	case "openai-root":
		// 版本段不是 /v1 时（如智谱 /coding/paas/v4），根目录可能仍挂在
		// {base}/v1/models；与 /models 一起作为候选，由上游实际路径决定。
		normalized, _ := normalizeBaseURL(baseURL)
		lower := strings.ToLower(normalized)
		if !strings.HasSuffix(baseURL, "#") && versionSuffixPattern.MatchString(normalized) && !strings.HasSuffix(lower, "/v1") {
			return normalized + "/v1/models", nil
		}
		return buildRootModelsURL(baseURL), nil
	default:
		return "", fmt.Errorf("unknown discovery method: %s", method)
	}
}

type modelsHTTPError struct {
	status int
	// detail 是脱敏、截断后的上游错误体，便于定位鉴权或路径问题。
	detail string
}

func (e *modelsHTTPError) Error() string {
	if e.detail == "" {
		return fmt.Sprintf("模型目录返回 HTTP %d", e.status)
	}
	return fmt.Sprintf("模型目录返回 HTTP %d: %s", e.status, e.detail)
}

func discoverModelsForKey(
	ctx context.Context,
	cfgManager *config.ConfigManager,
	upstream *config.UpstreamConfig,
	apiKey string,
	baseURLs []string,
) ([]string, string, error) {
	if len(orderedDiscoveryMethods(upstream.ServiceType)) == 0 {
		return nil, "", fmt.Errorf("不支持的模型发现协议 %q", upstream.ServiceType)
	}
	attemptErrors := make([]string, 0, len(baseURLs)*4)

	for i, baseURL := range baseURLs {
		attempts, err := discoveryAttempts(upstream.ServiceType, baseURL)
		if err != nil {
			return nil, "", err
		}
		target := upstream.ForBaseURL(baseURL)
		cfgManager.BindClientIdentity(&target, "")
		// 同一地址的候选路径和分页共享预算，给后续地址留出时间。
		deadline := time.Now().Add(modelsRequestTimeout)
		if end, ok := ctx.Deadline(); ok {
			deadline = time.Now().Add(time.Until(end) / time.Duration(len(baseURLs)-i))
		}
		for _, attempt := range attempts {
			attemptCtx, cancel := context.WithDeadline(ctx, deadline)
			models, err := fetchModelsByAttempt(attemptCtx, cfgManager, &target, apiKey, attempt)
			cancel()
			if err != nil {
				redacted := upstreamreq.RedactError(err, []string{attempt.URL, baseURL}, apiKey)
				detail := fmt.Sprintf("%s@%s: %v", attempt.Method, upstreamreq.RedactURL(attempt.URL), redacted)
				var statusErr *modelsHTTPError
				var networkErr net.Error
				switch {
				case ctx.Err() != nil:
					return nil, "", ctx.Err()
				case errors.As(err, &statusErr) && (statusErr.status == 404 || statusErr.status == 405):
					attemptErrors = append(attemptErrors, detail)
					continue
				case statusErr != nil && statusErr.status >= 500, errors.As(err, &networkErr), errors.Is(err, io.ErrUnexpectedEOF):
					// 连接失败或上游故障只切换已启用地址，不在同一地址反复猜路径。
					if i+1 == len(baseURLs) {
						return nil, "", fmt.Errorf("%s: %w", upstreamreq.RedactURL(attempt.URL), redacted)
					}
					attemptErrors = append(attemptErrors, detail)
				default:
					return nil, "", fmt.Errorf("%s: %w", upstreamreq.RedactURL(attempt.URL), redacted)
				}
				break
			}
			models = utils.DedupeSortedStrings(models)
			reportedMethod := attempt.Method
			if reportedMethod == "anthropic-root" {
				// 兼容根的目录仍属 Anthropic 协议，对前端暴露统一的归属名。
				reportedMethod = "anthropic"
			}
			log.Printf("[Models-Discover] 渠道 %s key=%s endpoint=%s method=%s 获取模型 %d 个",
				upstream.Name, keyFingerprint(apiKey), upstreamreq.RedactURL(attempt.URL), reportedMethod, len(models))
			return models, reportedMethod, nil
		}
	}

	if len(attemptErrors) == 0 {
		return nil, "", fmt.Errorf("未找到可用的上游模型目录")
	}
	// Keep the error message useful but bounded.
	if len(attemptErrors) > maxDiscoveryErrorParts {
		attemptErrors = append(attemptErrors[:maxDiscoveryErrorParts], fmt.Sprintf("...(%d more)", len(attemptErrors)-maxDiscoveryErrorParts))
	}
	return nil, "", fmt.Errorf("获取上游模型目录失败: %s", strings.Join(attemptErrors, "; "))
}

func fetchModelsByAttempt(
	ctx context.Context,
	cfgManager *config.ConfigManager,
	upstream *config.UpstreamConfig,
	apiKey string,
	attempt discoveryAttempt,
) ([]string, error) {
	switch attempt.Method {
	case "anthropic", "anthropic-root":
		return fetchPaginatedModels(ctx, cfgManager, upstream, apiKey, attempt, "after_id",
			"Anthropic 模型目录分页未完成：游标缺失或重复", parseAnthropicPage)
	case "gemini":
		return fetchPaginatedModels(ctx, cfgManager, upstream, apiKey, attempt, "pageToken",
			"Gemini 模型目录分页未完成：游标重复", parseGeminiPage)
	}

	parse := parseModelsFlexible
	if attempt.Method == "ollama" {
		parse = parseOllamaModels
	}
	body, err := fetchModelsBody(ctx, cfgManager, upstream, apiKey, attempt.URL, attempt.AuthStyle)
	if err != nil {
		return nil, err
	}
	models, err := parse(body)
	if err != nil {
		return nil, fmt.Errorf("%s 目录解析失败: %w", attempt.Method, err)
	}
	return models, nil
}

func fetchPaginatedModels(
	ctx context.Context,
	cfgManager *config.ConfigManager,
	upstream *config.UpstreamConfig,
	apiKey string,
	attempt discoveryAttempt,
	cursorParam, cursorError string,
	parse func([]byte) (modelsPage, error),
) ([]string, error) {
	allModels := make([]string, 0, 64)
	seen := make(map[string]bool)
	reqURL := attempt.URL
	for range maxModelListPages {
		body, err := fetchModelsBody(ctx, cfgManager, upstream, apiKey, reqURL, attempt.AuthStyle)
		if err != nil {
			return nil, err
		}
		page, err := parse(body)
		if err != nil {
			return nil, fmt.Errorf("%s 目录解析失败: %w", attempt.Method, err)
		}
		allModels = append(allModels, page.models...)
		if !page.hasMore {
			return allModels, nil
		}
		if page.cursor == "" || seen[page.cursor] {
			return nil, errors.New(cursorError)
		}
		seen[page.cursor] = true
		reqURL = setQueryParam(attempt.URL, cursorParam, page.cursor)
	}
	return nil, fmt.Errorf("模型目录超过 %d 页，结果未完整取得", maxModelListPages)
}

func fetchModelsBody(
	ctx context.Context,
	cfgManager *config.ConfigManager,
	upstream *config.UpstreamConfig,
	apiKey string,
	reqURL string,
	authStyle string,
) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	if err := applyModelsAuth(req, apiKey, authStyle); err != nil {
		return nil, err
	}
	applyModelsDisguise(req, upstream)

	client, err := httpclient.GetManager().GetStandardClientForUpstream(modelsRequestTimeout, cfgManager, upstream)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelListBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxModelListBodyBytes {
		return nil, fmt.Errorf("模型目录单页超过 8 MiB")
	}
	body, _, err = codec.DecompressBodyWithLimit(resp.Header.Get("Content-Encoding"), body, maxModelListBodyBytes)
	if err != nil {
		return nil, fmt.Errorf("模型目录解压失败: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &modelsHTTPError{status: resp.StatusCode, detail: errorDetail(body, apiKey)}
	}
	return body, nil
}

// errorDetail 生成错误响应体的可读摘要：截断并移除密钥，
// 避免把几十 KB 的 HTML 404 页或含 Key 的报错原样回给前端。
func errorDetail(body []byte, apiKey string) string {
	const (
		maxErrorDetailRunes = 512
		maxErrorDetailBytes = 4096
	)
	if len(body) > maxErrorDetailBytes {
		body = body[:maxErrorDetailBytes]
	}
	text := strings.TrimSpace(strings.ToValidUTF8(string(body), " "))
	if key := strings.TrimSpace(apiKey); key != "" {
		text = strings.ReplaceAll(text, key, "[redacted]")
	}
	if runes := []rune(text); len(runes) > maxErrorDetailRunes {
		text = string(runes[:maxErrorDetailRunes]) + "…"
	}
	return strings.Join(strings.Fields(text), " ")
}

func applyModelsAuth(req *http.Request, apiKey string, authStyle string) error {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	// 无 UA 的请求会被前置 Cloudflare/WAF 直接 403，与真实对话请求保持一致。
	req.Header.Set("User-Agent", "api-proxy")

	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil
	}

	switch authStyle {
	case "anthropic":
		// 与真实 Messages 请求共用同一鉴权选择：sk-ant-* 用 x-api-key，
		// 其余（Claude Code 订阅令牌、Anthropic 兼容网关的三方 Key）用 Bearer。
		upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		req.Header.Set("x-goog-api-key", apiKey)
	case "azure":
		req.Header.Set("api-key", apiKey)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+apiKey)
	case "auto":
		// OpenAI 系渠道的鉴权由 SetAuthenticationHeader 统一决定，与对话请求一致。
		upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
	default:
		return fmt.Errorf("unknown models auth style: %s", authStyle)
	}
	return nil
}

// applyModelsDisguise 按渠道配置或全局默认身份应用客户端伪装头，
// 未启用伪装时保留默认的 api-proxy UA。
func applyModelsDisguise(req *http.Request, upstream *config.UpstreamConfig) {
	if upstream == nil {
		return
	}
	compatibility, identity := upstream.ResolveClientIdentity()
	if !compatibility {
		return
	}
	switch identity {
	case upstreamreq.IdentityKindClaude:
		upstreamreq.ApplyClaudeCodeDisguise(req.Header, false)
	case upstreamreq.IdentityKindCodex:
		upstreamreq.ApplyCodexDisguise(req.Header, false)
	case upstreamreq.IdentityKindAntigravity:
		upstreamreq.ApplyAntigravityDisguise(req.Header, false)
	case upstreamreq.IdentityKindOpenCode:
		upstreamreq.ApplyOpenCodeDisguise(req.Header, false)
	}
}

func buildVersionedModelsURL(baseURL string) string {
	baseURL, skipVersionPrefix := normalizeBaseURL(baseURL)
	endpoint := "/models"
	if !skipVersionPrefix && !versionSuffixPattern.MatchString(baseURL) {
		endpoint = "/v1" + endpoint
	}
	return baseURL + endpoint
}

func buildRootModelsURL(baseURL string) string {
	baseURL, _ = normalizeBaseURL(baseURL)
	return baseURL + "/models"
}

func buildAzureModelsURL(baseURL string) string {
	baseURL, _ = normalizeBaseURL(baseURL)
	// Azure OpenAI: {endpoint}/openai/models?api-version=...
	reqURL := baseURL
	lower := strings.ToLower(baseURL)
	switch {
	case strings.HasSuffix(lower, "/openai/models"), strings.HasSuffix(lower, "/models"):
		// already a models path
	case strings.HasSuffix(lower, "/openai"):
		reqURL = baseURL + "/models"
	case strings.Contains(lower, "/openai/"):
		reqURL = baseURL + "/models"
	default:
		reqURL = baseURL + "/openai/models"
	}
	query := url.Values{}
	query.Set("api-version", azureModelsAPIVersion)
	return appendQuery(reqURL, query)
}

func buildGeminiModelsURL(baseURL string) string {
	baseURL, _ = normalizeBaseURL(baseURL)
	if i := strings.LastIndex(baseURL, "/models/"); i >= 0 && (strings.HasSuffix(baseURL, ":generateContent") || strings.HasSuffix(baseURL, ":streamGenerateContent")) {
		baseURL = baseURL[:i]
	}
	baseURL = stripGeminiVersionSuffix(baseURL)
	return baseURL + "/v1beta/models"
}

func buildOllamaTagsURL(baseURL string) string {
	baseURL, _ = normalizeBaseURL(baseURL)
	return baseURL + "/api/tags"
}

func stripGeminiVersionSuffix(baseURL string) string {
	for {
		lower := strings.ToLower(baseURL)
		switch {
		case strings.HasSuffix(lower, "/v1beta"):
			baseURL = baseURL[:len(baseURL)-len("/v1beta")]
		case strings.HasSuffix(lower, "/v1"):
			baseURL = baseURL[:len(baseURL)-len("/v1")]
		default:
			return strings.TrimRight(baseURL, "/")
		}
		baseURL = strings.TrimRight(baseURL, "/")
	}
}

func normalizeBaseURL(baseURL string) (string, bool) {
	baseURL = strings.TrimSpace(baseURL)
	skipVersionPrefix := strings.HasSuffix(baseURL, "#")
	if skipVersionPrefix {
		baseURL = strings.TrimSuffix(baseURL, "#")
	}
	baseURL = strings.TrimRight(baseURL, "/")

	// Users often paste a full chat/completions (or similar) endpoint as base URL.
	// Strip known accidental API path suffixes so /models discovery can work.
	baseURL = stripAccidentalAPIPath(baseURL)
	return baseURL, skipVersionPrefix
}

func stripAccidentalAPIPath(baseURL string) string {
	lower := strings.ToLower(baseURL)
	suffixes := []string{
		"/chat/completions",
		"/completions",
		"/messages",
		"/responses",
		"/embeddings",
		"/images/generations",
		"/images/edits",
		"/decisions",
		"/models",
		"/audio/speech",
		"/audio/transcriptions",
	}
	for _, suffix := range suffixes {
		if strings.HasSuffix(lower, suffix) {
			return baseURL[:len(baseURL)-len(suffix)]
		}
	}
	return baseURL
}

func appendQuery(rawURL string, values url.Values) string {
	if len(values) == 0 {
		return rawURL
	}
	encoded := values.Encode()
	if encoded == "" {
		return rawURL
	}
	if strings.Contains(rawURL, "?") {
		return rawURL + "&" + encoded
	}
	return rawURL + "?" + encoded
}

// setQueryParam 在保留其他参数的前提下替换一个查询参数。
func setQueryParam(rawURL, key, value string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	query := parsed.Query()
	query.Set(key, value)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}
