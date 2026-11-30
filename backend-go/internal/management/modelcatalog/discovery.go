package modelcatalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"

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
)

func orderedDiscoveryMethods(serviceType string) []string {
	switch strings.ToLower(strings.TrimSpace(serviceType)) {
	case "claude", "anthropic":
		return []string{"anthropic"}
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

type modelsHTTPError struct {
	status int
}

func (e *modelsHTTPError) Error() string { return fmt.Sprintf("模型目录返回 HTTP %d", e.status) }

func discoverModelsForKey(
	ctx context.Context,
	cfgManager *config.ConfigManager,
	upstream *config.UpstreamConfig,
	apiKey string,
	baseURLs []string,
) ([]string, string, error) {
	methods := orderedDiscoveryMethods(upstream.ServiceType)
	if len(methods) == 0 {
		return nil, "", fmt.Errorf("不支持的模型发现协议 %q", upstream.ServiceType)
	}
	attemptErrors := make([]string, 0, len(baseURLs)*len(methods))

	for _, baseURL := range baseURLs {
		for _, method := range methods {
			models, err := fetchModelsByMethod(ctx, cfgManager, upstream, apiKey, baseURL, method)
			if err != nil {
				var statusErr *modelsHTTPError
				if !errors.As(err, &statusErr) || statusErr.status != http.StatusNotFound {
					return nil, "", upstreamreq.RedactError(err, []string{baseURL}, apiKey)
				}
				attemptErrors = append(attemptErrors, fmt.Sprintf("%s@%s: %v", method, upstreamreq.RedactURL(baseURL), err))
				continue
			}
			models = utils.DedupeSortedStrings(models)
			log.Printf("[Models-Discover] 渠道 %s key=%s baseURL=%s method=%s 获取模型 %d 个",
				upstream.Name, keyFingerprint(apiKey), upstreamreq.RedactURL(baseURL), method, len(models))
			return models, method, nil
		}
	}

	if len(attemptErrors) == 0 {
		return nil, "", fmt.Errorf("models endpoint returned no models")
	}
	// Keep the error message useful but bounded.
	const maxErrorParts = 8
	if len(attemptErrors) > maxErrorParts {
		attemptErrors = append(attemptErrors[:maxErrorParts], fmt.Sprintf("...(%d more)", len(attemptErrors)-maxErrorParts))
	}
	return nil, "", fmt.Errorf("all discovery methods failed: %s", strings.Join(attemptErrors, "; "))
}

func fetchModelsByMethod(
	ctx context.Context,
	cfgManager *config.ConfigManager,
	upstream *config.UpstreamConfig,
	apiKey, baseURL, method string,
) ([]string, error) {
	var reqURL string
	authStyle := "bearer"
	parse := parseModelsFlexible
	switch method {
	case "anthropic", "gemini":
		return fetchPaginatedModels(ctx, cfgManager, upstream, apiKey, baseURL, method)
	case "ollama":
		reqURL = buildOllamaTagsURL(baseURL)
		parse = parseOllamaModels
	case "azure":
		reqURL = buildAzureModelsURL(baseURL)
		authStyle = "azure"
	case "openai-v1":
		reqURL = buildVersionedModelsURL(baseURL)
	case "openai-root":
		reqURL = buildRootModelsURL(baseURL)
	default:
		return nil, fmt.Errorf("unknown discovery method: %s", method)
	}

	body, err := fetchModelsBody(ctx, cfgManager, upstream, apiKey, reqURL, authStyle)
	if err != nil {
		return nil, err
	}
	models, err := parse(body)
	if err != nil {
		return nil, fmt.Errorf("%s 目录解析失败: %w", method, err)
	}
	return models, nil
}

func fetchPaginatedModels(
	ctx context.Context,
	cfgManager *config.ConfigManager,
	upstream *config.UpstreamConfig,
	apiKey, baseURL, method string,
) ([]string, error) {
	var reqURL, cursorParam, cursorError string
	var query url.Values
	var parse func([]byte) (modelsPage, error)
	switch method {
	case "anthropic":
		reqURL = buildVersionedModelsURL(baseURL)
		query = url.Values{"limit": {"1000"}}
		cursorParam, cursorError = "after_id", "Anthropic 模型目录分页未完成：游标缺失或重复"
		parse = parseAnthropicPage
	case "gemini":
		reqURL = buildGeminiModelsURL(baseURL)
		query = url.Values{"pageSize": {"100"}}
		cursorParam, cursorError = "pageToken", "Gemini 模型目录分页未完成：游标重复"
		parse = parseGeminiPage
	default:
		return nil, fmt.Errorf("unknown discovery method: %s", method)
	}

	allModels := make([]string, 0, 64)
	seen := make(map[string]bool)
	for range maxModelListPages {
		body, err := fetchModelsBody(ctx, cfgManager, upstream, apiKey, appendQuery(reqURL, query), method)
		if err != nil {
			return nil, err
		}
		page, err := parse(body)
		if err != nil {
			return nil, fmt.Errorf("%s parse: %w", method, err)
		}
		allModels = append(allModels, page.models...)
		if !page.hasMore {
			return allModels, nil
		}
		if page.cursor == "" || seen[page.cursor] {
			return nil, errors.New(cursorError)
		}
		seen[page.cursor] = true
		query.Set(cursorParam, page.cursor)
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
	applyModelsAuth(req, apiKey, authStyle)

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
		return nil, &modelsHTTPError{status: resp.StatusCode}
	}
	return body, nil
}

func applyModelsAuth(req *http.Request, apiKey string, authStyle string) {
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")

	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" || authStyle == "none" {
		return
	}

	switch authStyle {
	case "anthropic":
		req.Header.Set("x-api-key", apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	case "gemini":
		req.Header.Set("x-goog-api-key", apiKey)
	case "azure":
		req.Header.Set("api-key", apiKey)
	case "x-api-key":
		req.Header.Set("x-api-key", apiKey)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+apiKey)
	default:
		upstreamreq.SetAuthenticationHeader(req.Header, apiKey)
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
