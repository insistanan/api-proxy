package modelcatalog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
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

// discoveryAttempt 是一次具体的模型目录请求：URL、协议方法与鉴权方式均已确定。
type discoveryAttempt struct {
	Method    string
	URL       string
	AuthStyle string
}

// discoveryCandidate 是一个候选服务根地址。OpenAICompatible 表示该根是
// OpenAI 兼容入口（例如百炼 /compatible-mode），必须用 Bearer 头并按 OpenAI 目录解析。
type discoveryCandidate struct {
	Base             string
	OpenAICompatible bool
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

	body, err := utils.ReadAllWithLimit(resp.Body, resp.ContentLength, maxModelListBodyBytes)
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
