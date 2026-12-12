package channelcrud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
)

const URLProbeTimeout = 8 * time.Second

type URLProbeResult struct {
	LatencyMS  float64 `json:"latencyMs"`
	StatusCode int     `json:"statusCode"`
	Protocol   string  `json:"protocol,omitempty"`
	Reachable  bool    `json:"reachable"`
	Error      string  `json:"error,omitempty"`
}

// ProbeURL 仅探测响应头，不发送凭据或模型生成请求，也不改变渠道健康状态。
func ProbeURL(ctx context.Context, cfg *config.ConfigManager, upstream *config.UpstreamConfig) (URLProbeResult, error) {
	address, err := url.Parse(strings.TrimSpace(upstream.BaseURL))
	if err != nil || address.Hostname() == "" || (address.Scheme != "http" && address.Scheme != "https") || address.User != nil || address.Fragment != "" {
		return URLProbeResult{}, &config.ConfigError{Message: "测速地址必须是不含用户信息或片段的 HTTP(S) URL"}
	}
	// 隔离连接池，使各地址均包含建连耗时，避免最近使用的地址占优。
	client, err := httpclient.NewClientManager().GetStandardClientForUpstream(URLProbeTimeout, cfg, upstream)
	if err != nil {
		return URLProbeResult{}, fmt.Errorf("创建测速客户端: %w", err)
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, URLProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, address.String(), nil)
	if err != nil {
		return URLProbeResult{}, fmt.Errorf("创建测速请求: %w", err)
	}
	req.Close = true
	start := time.Now()
	response, err := client.Do(req)
	result := URLProbeResult{LatencyMS: float64(time.Since(start).Microseconds()) / 1000}
	if err != nil {
		// 不回传底层错误中的完整 URL、查询参数或代理凭据。
		result.Error = "连接失败，请检查地址、网络、代理、HTTP 版本或 TLS 设置"
		if errors.Is(err, context.DeadlineExceeded) {
			result.Error = "测速超时（8 秒）"
		} else if errors.Is(err, context.Canceled) {
			return URLProbeResult{}, fmt.Errorf("测速已取消: %w", err)
		}
		return result, nil
	}
	if err := response.Body.Close(); err != nil {
		return URLProbeResult{}, fmt.Errorf("关闭测速响应: %w", err)
	}
	result.StatusCode = response.StatusCode
	result.Protocol = response.Proto
	// 401/404/405 等仍表示已收到 HTTP 响应，不能误判为连接故障。
	result.Reachable = response.StatusCode < http.StatusInternalServerError
	if !result.Reachable {
		result.Error = fmt.Sprintf("上游返回 HTTP %d", response.StatusCode)
	}
	return result, nil
}
