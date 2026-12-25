package cachekeepalive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/utils"
	"insistanan/api-proxy/internal/protocol/sse"
	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/logger"
)

type sendResult struct {
	sent       bool
	sentAt     time.Time
	usage      *types.Usage
	err        error
	expiresAt  time.Time
	statusCode int
}

func newSender(cfg *config.ConfigManager, recorders ...func(tokenusage.Fact)) func(context.Context, *snapshot) sendResult {
	var renewing sync.Map
	return func(ctx context.Context, s *snapshot) (result sendResult) {
		attemptID := logger.NewRequestID()
		defer func() {
			if s.mode == "explicit" {
				log.Printf("[CacheKeepalive-Result] 会话=%s 渠道=%s attemptId=%s 模式=显式缓存续期 已更新=%t 到期=%s 结果=%v",
					s.source.ConversationID, s.source.Upstream.ID, attemptID, result.sent, result.expiresAt.Format(time.RFC3339), result.err)
				return
			}
			tokens, output, usageErr := usageNumbers(result.usage)
			if result.sent && s.mode != "explicit" && (result.statusCode != http.StatusTooManyRequests || result.usage != nil) {
				fact := tokenusage.Fact{AttemptID: attemptID, At: time.Now(), Protocol: "cache_keepalive/" + s.source.Upstream.ServiceType,
					Model: s.model, Source: tokenusage.SourceUpstream, Input: tokens.Input, InputTotal: tokens.InputTotal,
					CacheRead: tokens.CacheRead, CacheCreation: tokens.CacheCreation, Output: output}
				if usageErr != nil {
					fact.Source = tokenusage.SourceMissing
				}
				for _, record := range recorders {
					if record != nil {
						record(fact)
					}
				}
			}
			log.Printf("[CacheKeepalive-Result] 会话=%s 渠道=%s attemptId=%s 已发送=%t 输入=%d 缓存读取=%d 缓存写入=%d 输出=%d 用量状态=%v 结果=%v",
				s.source.ConversationID, s.source.Upstream.ID, attemptID, result.sent,
				tokens.Input, tokens.CacheRead, tokens.CacheCreation, output, usageErr, result.err)
		}()
		// 缓存窗口限制开始发送的时间；整轮截止时间同时约束发送和响应读取。
		ctx, cancel := context.WithTimeout(ctx, requestTimeout)
		defer cancel()
		if !s.deadline.IsZero() {
			var cancelDeadline context.CancelFunc
			ctx, cancelDeadline = context.WithDeadline(ctx, s.deadline)
			defer cancelDeadline()
		}
		if ctx.Err() != nil {
			result.err = errors.New("保活已取消或达到持续时间上限，不发送请求")
			return
		}
		ctx = logger.ContextWithAttemptID(ctx, attemptID)
		ctx = s.source.AntigravityVersion.Bind(ctx)
		if s.mode == "explicit" {
			resource, err := url.Parse(s.cacheURL)
			if err != nil {
				result.err = errors.New("缓存资源地址无效")
				return
			}
			resource.RawQuery, resource.Fragment = "", ""
			// GET 和 PATCH 跨两次准入；整轮互斥，避免共享资源被旧读取结果缩短期限。
			key := resource.String()
			if _, busy := renewing.LoadOrStore(key, struct{}{}); busy {
				result.err = errors.New("同一 Gemini 缓存资源正在续期，停止重复任务")
				return
			}
			defer renewing.Delete(key)
			return renewGeminiCache(ctx, cfg, s)
		}
		ctx = backgroundRequestContext(ctx, cfg, s.source.Upstream, s.source.APIKey)
		ctx = httpclient.WithSendObserver(ctx, func() { result.sent, result.sentAt = true, time.Now() })
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.source.URL, bytes.NewReader(s.body))
		if err != nil {
			result.err = errors.New("无法构造保活上游请求")
			return
		}
		req.Header = keepaliveHeaders(s.source.Header)
		req.Header.Set("Accept", "application/json")
		if s.stream {
			req.Header.Set("Accept", "text/event-stream")
		}
		proxyURL, err := cfg.ResolveUpstreamProxyURL(s.source.Upstream)
		if err != nil {
			result.err = errors.New("无法解析保活渠道的代理配置")
			return
		}
		if s.ttl > 0 && !time.Now().Before(s.lastSent.Add(s.ttl-expiryMargin)) {
			result.err = errors.New("已错过缓存续期窗口，不重建过期缓存")
			return
		}
		resp, err := httpclient.Send(req, httpclient.SendOptions{IsStream: s.stream, Timeout: requestTimeout,
			ResponseHeaderTimeout: requestTimeout, StreamIdleTimeout: requestTimeout, StreamLabel: "CacheKeepalive",
			ProxyURL: proxyURL, InsecureSkipVerify: s.source.Upstream.InsecureSkipVerify})
		if err != nil {
			switch {
			case errors.Is(err, upstreamcontrol.ErrBackgroundBusy):
				result.err = upstreamcontrol.ErrBackgroundBusy
			case errors.Is(err, context.Canceled):
				result.err = errors.New("保活请求已取消")
			case errors.Is(err, context.DeadlineExceeded):
				result.err = errors.New("保活请求超时")
			default:
				// 网络错误可包含目标 URL 和查询凭据，管理状态只展示明确的失败类别。
				result.err = errors.New("保活上游发送失败，本轮已停止")
			}
			return
		}
		result.statusCode = resp.StatusCode
		body, readErr := utils.ReadAllWithLimit(resp.Body, resp.ContentLength, 1<<20)
		closeErr := resp.Body.Close()
		if sse.IsEventStreamContentType(resp.Header.Get("Content-Type")) || bytes.HasPrefix(bytes.TrimSpace(body), []byte("data:")) || bytes.HasPrefix(bytes.TrimSpace(body), []byte("event:")) {
			result.usage, result.err = parseStreamResponse(s.source.Upstream.ServiceType, body, resp.StatusCode)
		} else {
			result.usage, result.err = parseProtocolResponse(s.source.Upstream.ServiceType, body, resp.StatusCode)
		}
		if readErr != nil || closeErr != nil || len(body) > 1<<20 {
			result.err = errors.Join(result.err, errors.New("保活上游响应不完整或超过大小上限"))
		}
		return
	}
}

// 保活请求沿用真实请求的头部，但去掉逐次变化的标识与压缩协商。
func keepaliveHeaders(header http.Header) http.Header {
	cloned := header.Clone()
	for _, name := range []string{"Content-Length", "Accept-Encoding", "Idempotency-Key", "X-Idempotency-Key", "X-Request-Id", "X-Client-Request-Id"} {
		cloned.Del(name)
	}
	return cloned
}

// 保活请求使用独立的后台准入作用域，不占用前台请求的排队额度。
func backgroundRequestContext(ctx context.Context, cfg *config.ConfigManager, upstream *config.UpstreamConfig, apiKey string) context.Context {
	ctx = cfg.UpstreamRequestContext(upstreamcontrol.WithScope(ctx), upstream, apiKey)
	return upstreamcontrol.WithBackgroundAdmission(ctx)
}

func parseResponse(body []byte, statusCode int) (*types.Usage, error) {
	var envelope struct {
		Type       string          `json:"type"`
		StopReason string          `json:"stop_reason"`
		Error      json.RawMessage `json:"error"`
		Usage      *struct {
			types.Usage
			InputTokens          *int `json:"input_tokens"`
			OutputTokens         *int `json:"output_tokens"`
			CacheReadInputTokens *int `json:"cache_read_input_tokens"`
			CacheCreation        *struct {
				FiveMinutes int `json:"ephemeral_5m_input_tokens"`
				OneHour     int `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, errors.New("保活上游未返回完整 JSON 响应")
	}
	var usage *types.Usage
	if envelope.Usage != nil {
		u := envelope.Usage
		if u.InputTokens == nil || u.OutputTokens == nil || u.CacheReadInputTokens == nil {
			return nil, errors.New("保活上游缺少完整输入、输出或缓存读取用量")
		}
		usage = &u.Usage
		usage.InputTokens, usage.OutputTokens, usage.CacheReadInputTokens = *u.InputTokens, *u.OutputTokens, *u.CacheReadInputTokens
		if u.CacheCreation != nil {
			usage.CacheCreation5mInputTokens = u.CacheCreation.FiveMinutes
			usage.CacheCreation1hInputTokens = u.CacheCreation.OneHour
		}
	}
	if statusCode < 200 || statusCode >= 300 || envelope.Type == "error" || len(envelope.Error) > 0 && string(envelope.Error) != "null" {
		return usage, fmt.Errorf("保活上游拒绝请求（HTTP %d），不重试或切换目标", statusCode)
	}
	if envelope.Type != "message" {
		return usage, errors.New("保活上游未返回 Messages 响应")
	}
	if err := keepaliveCompletion("claude", envelope.StopReason); err != nil {
		return usage, err
	}
	_, _, err := usageNumbers(usage)
	return usage, err
}

type geminiCacheResource struct {
	Name       string    `json:"name"`
	ExpireTime time.Time `json:"expireTime"`
}

// 显式缓存的读取不会刷新 TTL；必须更新资源，并核验服务端返回的到期时间。
func renewGeminiCache(ctx context.Context, cfg *config.ConfigManager, s *snapshot) (result sendResult) {
	proxyURL, err := cfg.ResolveUpstreamProxyURL(s.source.Upstream)
	if err != nil {
		result.err = errors.New("无法解析缓存续期的代理配置")
		return
	}
	ctx = backgroundRequestContext(ctx, cfg, s.source.Upstream, s.source.APIKey)
	call := func(method, target string, body []byte) (geminiCacheResource, error) {
		resourceURL, err := url.Parse(target)
		if err != nil {
			return geminiCacheResource{}, errors.New("缓存资源地址无效")
		}
		query := resourceURL.Query()
		// CachedContent 的完整资源包含上下文，续期只读取元数据。
		query.Set("fields", "name,expireTime")
		resourceURL.RawQuery = query.Encode()
		requestCtx := ctx
		if method == http.MethodPatch {
			requestCtx = httpclient.WithSendObserver(ctx, func() { result.sent = true; result.sentAt = time.Now() })
		}
		req, err := http.NewRequestWithContext(requestCtx, method, resourceURL.String(), bytes.NewReader(body))
		if err != nil {
			return geminiCacheResource{}, errors.New("构造缓存续期请求失败")
		}
		req.Header = keepaliveHeaders(s.source.Header)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		resp, err := httpclient.Send(req, httpclient.SendOptions{
			Timeout: requestTimeout, ResponseHeaderTimeout: requestTimeout,
			ProxyURL: proxyURL, InsecureSkipVerify: s.source.Upstream.InsecureSkipVerify,
		})
		if err != nil {
			if errors.Is(err, upstreamcontrol.ErrBackgroundBusy) {
				return geminiCacheResource{}, upstreamcontrol.ErrBackgroundBusy
			}
			return geminiCacheResource{}, errors.New("Gemini 缓存资源请求失败或已取消，不重试")
		}
		result.statusCode = resp.StatusCode
		data, readErr := utils.ReadAllWithLimit(resp.Body, resp.ContentLength, 64<<10)
		if err := errors.Join(readErr, resp.Body.Close()); err != nil || len(data) > 64<<10 {
			return geminiCacheResource{}, errors.New("缓存资源响应不完整或超过大小上限")
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return geminiCacheResource{}, fmt.Errorf("Gemini 缓存资源请求被拒绝（HTTP %d）", resp.StatusCode)
		}
		var resource geminiCacheResource
		if json.Unmarshal(data, &resource) != nil || resource.Name != s.cacheName || resource.ExpireTime.IsZero() {
			return resource, errors.New("Gemini 未返回匹配的缓存资源及到期时间")
		}
		return resource, nil
	}
	resource, err := call(http.MethodGet, s.cacheURL, nil)
	if err != nil {
		result.err = err
		return
	}
	now := time.Now()
	if !resource.ExpireTime.After(now) {
		result.err = errors.New("Gemini 显式缓存已过期，不重建资源")
		return
	}
	// 留出下一轮续期余量，且不把显式缓存的收费保留期延长到本轮时限之外。
	desired := minTime(now.Add(2*time.Duration(s.policy.IntervalSeconds)*time.Second+expiryMargin), s.deadline)
	if !desired.After(now) {
		result.err = errors.New("已达到最长保活时间")
		return
	}
	if !desired.After(resource.ExpireTime) {
		result.sentAt, result.expiresAt = now, resource.ExpireTime
		return
	}
	u, err := url.Parse(s.cacheURL)
	if err != nil {
		result.err = errors.New("缓存资源地址无效")
		return
	}
	query := u.Query()
	query.Set("updateMask", "expireTime")
	u.RawQuery = query.Encode()
	body, err := json.Marshal(map[string]string{"expireTime": desired.UTC().Format(time.RFC3339Nano)})
	if err != nil {
		result.err = fmt.Errorf("编码缓存续期参数: %w", err)
		return
	}
	updated, err := call(http.MethodPatch, u.String(), body)
	if err != nil {
		result.err = err
		return
	}
	if updated.ExpireTime.Before(desired.Add(-time.Second)) {
		result.err = errors.New("Gemini 返回的到期时间未达到请求的续期目标")
		return
	}
	result.expiresAt = updated.ExpireTime
	return
}
