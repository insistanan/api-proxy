package modelcatalog

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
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
