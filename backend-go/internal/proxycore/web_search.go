package proxycore

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/conversion"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/search"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

type SearchFailure struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func searchRequest(ctx context.Context, c config.SearchChannel, op conversion.SearchOperation) (*http.Request, error) {
	var body io.Reader
	if op.Method == "POST" {
		data, err := json.Marshal(op.Body)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, op.Method, strings.TrimRight(c.URL, "/")+op.Path, body)
	if err != nil {
		return nil, err
	}
	values := req.URL.Query()
	for k, v := range op.Params {
		if domains, ok := v.([]string); ok {
			for _, s := range domains {
				values.Add(k, s)
			}
		} else {
			values.Set(k, fmt.Sprint(v))
		}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch c.Auth {
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+c.Key)
	case "header":
		req.Header.Set(c.AuthName, c.Key)
	case "query":
		values.Set(c.AuthName, c.Key)
	}
	req.URL.RawQuery = values.Encode()
	return req, nil
}

func searchFailure(ctx context.Context, err error, stage string) *SearchFailure {
	if errors.Is(ctx.Err(), context.Canceled) {
		return &SearchFailure{499, "cancelled", "请求已取消"}
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || httpclient.IsTimeout(err) {
		return &SearchFailure{504, "timeout", stage + "超时"}
	}
	if errors.Is(err, upstreamcontrol.ErrRemoved) {
		return &SearchFailure{503, "unavailable", "渠道已停用"}
	}
	if upstreamcontrol.IsAdmissionError(err) {
		return &SearchFailure{429, "rate_limit", "搜索渠道繁忙"}
	}
	// 底层错误可能包含完整 URL、查询参数或代理凭据。
	var op *net.OpError
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	switch {
	case errors.As(err, &op) && op.Op == "proxyconnect":
		return &SearchFailure{502, "upstream_error", "无法连接出站代理，请检查代理地址和端口"}
	case errors.As(err, &cert):
		stage += "失败，TLS 证书验证未通过"
	case errors.As(err, &dns):
		stage += "失败，无法解析域名"
	case errors.As(err, &op) && op.Op == "dial":
		stage += "失败，无法建立网络连接"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		stage += "时连接提前关闭"
	default:
		stage += "失败，请检查服务地址和网络设置"
	}
	return &SearchFailure{502, "upstream_error", stage}
}

func searchResponse(ctx context.Context, resp *http.Response, stopRequest context.CancelFunc, q search.Query, c config.SearchChannel, op conversion.SearchOperation, entry *metrics.RequestLogEntry) (map[string]any, *SearchFailure) {
	defer resp.Body.Close()
	entry.UpstreamStatusCode = resp.StatusCode
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		entry.ErrorType = httpclient.ReadRejectionType(ctx, resp, stopRequest)
		switch resp.StatusCode {
		case http.StatusTooManyRequests:
			return nil, &SearchFailure{429, "rate_limit", "上游请求过多"}
		case http.StatusUnauthorized, http.StatusForbidden:
			return nil, &SearchFailure{502, "upstream_denied", "上游拒绝访问，请核对密钥与服务权限"}
		default:
			return nil, &SearchFailure{502, "upstream_error", fmt.Sprintf("搜索服务返回 HTTP %d", resp.StatusCode)}
		}
	}
	const maxBytes = 8 << 20
	data, err := utils.ReadAllWithLimit(resp.Body, resp.ContentLength, maxBytes)
	if err != nil {
		entry.ErrorType = httpclient.BodyErrorType(err, "read_body")
		return nil, searchFailure(resp.Request.Context(), err, "读取搜索服务响应")
	}
	if len(data) > maxBytes {
		return nil, &SearchFailure{502, "response_too_large", "搜索结果超过大小限制"}
	}
	var obj any
	if json.Unmarshal(data, &obj) != nil {
		return nil, &SearchFailure{502, "invalid_response", "搜索服务未返回有效 JSON"}
	}
	fields, _ := obj.(map[string]any)
	entry.SearchUsage = searchUsage(fields)
	result, err := search.Convert(c.Provider, q, op.Response, obj)
	if err != nil {
		if upstreamreq.IsUpstreamErrorEnvelope(data) {
			entry.ErrorType = upstreamreq.ResponseErrorType(resp.StatusCode, data)
		}
		return nil, &SearchFailure{502, "invalid_response", err.Error()}
	}
	if q.Native != nil {
		if q.Operation == "read" && result["document"].(search.Document).Truncated {
			return nil, &SearchFailure{502, "response_too_large", "正文超出网关限制"}
		}
		return fields, nil
	}
	result["channelId"] = c.ID
	result["provider"] = c.Provider
	result["requestId"] = entry.RequestID
	if result["mode"] == "raw" {
		if c.Key != "" {
			encoded, err := json.Marshal(result["raw"])
			if err != nil || bytes.Contains(encoded, []byte(c.Key)) {
				return nil, &SearchFailure{502, "invalid_response", "原始响应无法安全交付，请检查业务字段映射"}
			}
		}
		result["instructions"] = c.Instructions
	}
	return result, nil
}

func searchUsage(fields map[string]any) map[string]float64 {
	usage := map[string]float64{}
	if m, ok := fields["usage"].(map[string]any); ok {
		if n, ok := m["credits"].(float64); ok {
			usage["credits"] = n
		}
	}
	if m, ok := fields["costDollars"].(map[string]any); ok {
		if n, ok := m["total"].(float64); ok {
			usage["usd"] = n
		}
	}
	return usage
}

func SearchWeb(ctx context.Context, cm *config.ConfigManager, logs *metrics.RequestLogStore, s config.SearchSettings, q search.Query, id string) (out map[string]any, failure *SearchFailure) {
	c, err := s.Select(q.Operation, q.ChannelID)
	if err != nil {
		return nil, &SearchFailure{503, "unavailable", err.Error()}
	}
	if q.Native != nil && c.Provider != "deepseek" {
		return nil, &SearchFailure{400, "unsupported", "请指定 DeepSeek 搜索渠道"}
	}
	if err := q.Validate(c.Provider, c.Template, s.MaxResults, s.MaxChars); err != nil {
		return nil, &SearchFailure{400, "invalid_request", err.Error()}
	}
	op, err := q.Build(c.Provider, c.Template)
	if err != nil {
		return nil, &SearchFailure{400, "invalid_request", err.Error()}
	}
	start := time.Now()
	sent := false
	entry := metrics.RequestLogEntry{
		AttemptLog: metrics.AttemptLog{
			RequestID: id, AttemptID: id + "-1", APIType: "search",
			Status: "completed", StatusCode: 200, ChannelName: c.Name, ChannelIndex: -1,
		},
		StartedAt: start.UnixMilli(), Entry: q.Operation, SearchChannelID: c.ID,
		BaseURL: c.URL, UpstreamSent: &sent,
	}
	if c.Key != "" {
		entry.KeyMask = codec.MaskAPIKey(c.Key)
	}
	defer func() {
		entry.DurationMs = time.Since(start).Milliseconds()
		entry.Success = failure == nil
		if failure != nil {
			if failure.Code == "cancelled" {
				entry.Status, entry.ErrorType = "cancelled", "client_cancelled"
			} else {
				entry.Status = "failed"
			}
			entry.StatusCode = failure.Status
			if entry.ErrorType == "" {
				entry.ErrorType = failure.Code
			}
			entry.ErrorMessage = failure.Message
		}
		logs.Record(entry)
	}()
	timeout := time.Duration(s.TimeoutSeconds) * time.Second
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	lease, err := cm.AcquireSearch(ctx, c)
	if err != nil {
		if upstreamcontrol.IsLocalError(err) {
			entry.ErrorType = httpclient.SendErrorType(err)
		}
		return nil, searchFailure(ctx, err, "等待搜索渠道")
	}
	defer lease.Release()
	proxyURL, err := cm.ResolveUpstreamProxyURL(c.Upstream())
	if err != nil {
		return nil, &SearchFailure{502, "client_error", "无法解析搜索渠道的代理设置"}
	}
	client, err := httpclient.GetManager().GetClient(httpclient.ClientOptions{
		Timeout: timeout, ProxyURL: proxyURL,
		ResponseHeaderTimeout: time.Duration(cm.GetGatewaySettings().ResponseHeaderTimeout) * time.Second,
	})
	if err != nil {
		return nil, &SearchFailure{502, "client_error", "无法创建搜索服务连接，请检查代理设置"}
	}
	req, err := searchRequest(logger.ContextWithAttemptID(ctx, entry.AttemptID), c, op)
	if err != nil {
		return nil, &SearchFailure{400, "invalid_request", "无法构建搜索服务请求"}
	}
	var trace networkTrace
	req = trace.attach(req)
	sent = true
	resp, err := client.Do(req)
	trace.record(req, resp, "Search", proxyURL != "")
	if err != nil {
		entry.ErrorType = httpclient.SendErrorType(err)
		stage := "直连搜索服务"
		if proxyURL != "" {
			stage = "通过代理访问搜索服务"
		}
		return nil, searchFailure(ctx, err, stage)
	}
	return searchResponse(ctx, resp, cancel, q, c, op, &entry)
}
