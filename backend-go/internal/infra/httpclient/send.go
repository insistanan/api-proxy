// 共享发送流程：身份头、并发准入及流式空闲超时；业务结果由调用方处理。
package httpclient

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
)

// AdmissionEvent 描述一次上游并发准入的结果，供上层观测/日志记录器订阅，避免 infra 反向依赖 storage。
type AdmissionEvent struct {
	Ctx      context.Context
	Waited   time.Duration
	Attempts int
	Err      error
}

// ErrClientSetup 表示创建客户端时即失败，尚未发出请求。
var ErrClientSetup = errors.New("创建上游 HTTP 客户端失败")

var admissionEventObserver atomic.Value

// SetAdmissionEventObserver 注册上游准入事件回调（由 storage/logger 在初始化时挂载）。
func SetAdmissionEventObserver(fn func(AdmissionEvent)) {
	admissionEventObserver.Store(fn)
}

func notifyAdmissionEvent(event AdmissionEvent) {
	if fn, ok := admissionEventObserver.Load().(func(AdmissionEvent)); ok && fn != nil {
		fn(event)
	}
}

// SendOptions 描述一次上游发送的传输选项（由调用方解析后传入）。
type SendOptions struct {
	// IsStream 流式请求：不设整体超时，使用 identity 编码和空闲超时 reader。
	IsStream bool
	// Timeout 非流式请求的整体超时；零表示仅由 context 控制，IsStream 时忽略。
	Timeout time.Duration
	// ResponseHeaderTimeout 流式时必须大于零，覆盖连接、上传至收到响应头，正文另计空闲超时。
	ResponseHeaderTimeout time.Duration
	// ExtendedHeaderTimeout 仅在请求成功写完后生效，不改变整体期限。
	ExtendedHeaderTimeout time.Duration
	// ProxyURL 代理地址，空为直连。
	ProxyURL string
	// InsecureSkipVerify 跳过上游 TLS 证书验证。
	InsecureSkipVerify bool
	// StreamIdleTimeout 流式响应的空闲超时（IsStream 时生效）。
	StreamIdleTimeout time.Duration
	// StreamContentIdleTimeout 正文输出阶段的空闲超时，协议层经 StreamIdleControlOf 切换阶段；零表示不分阶段。
	StreamContentIdleTimeout time.Duration
	// StreamLabel 流式空闲超时日志的协议前缀（如 "Messages"）。
	StreamLabel string
	// ClassifyRateLimit 由调用方读取并解压 429 正文后区分模型满载与普通限流。
	ClassifyRateLimit bool
	// HeadersPrepared 为 true 表示调用方已对当前 req 完成 PrepareInferenceHeaders，避免重复清理与伪装。
	HeadersPrepared bool
}

// ShouldForceIdentityEncoding 判定是否应强制上游使用 identity 编码（禁止压缩）。
// 对流式响应（SSE）、流式端点（如 Gemini streamGenerateContent / alt=sse）
// 或指定 text/event-stream 的请求，必须强制 identity，防止上游压缩 SSE 流
// 导致分块按行解析失败。
func ShouldForceIdentityEncoding(req *http.Request, isStream bool) bool {
	if isStream {
		return true
	}
	if req == nil || req.URL == nil {
		return false
	}
	if strings.Contains(req.URL.Path, "streamGenerateContent") || strings.Contains(req.URL.RawQuery, "alt=sse") {
		return true
	}
	acceptHeader := strings.ToLower(req.Header.Get("Accept"))
	return strings.Contains(acceptHeader, "text/event-stream")
}

// Send 发送上游推理请求，复用客户端并遵守共享准入策略。
// 不执行额外的传输重试或重定向；重试由调用层决定。
// resp.Body 的关闭责任归调用方；取消经 req 自带的 context 传播。
// 返回错误时 resp 恒为 nil（无资源泄漏窗口）。
func Send(req *http.Request, opts SendOptions) (response *http.Response, resultErr error) {
	defer func() {
		if resultErr == nil {
			return
		}
		resultErr = upstreamreq.RedactError(resultErr, []string{req.URL.String(), opts.ProxyURL},
			strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer "), req.Header.Get("X-Api-Key"), req.Header.Get("X-Goog-Api-Key"))
	}()
	if !opts.HeadersPrepared {
		PrepareInferenceHeaders(req, opts.IsStream)
	}
	manager := GetManager()

	client, err := manager.GetClient(ClientOptions{
		IsStream: opts.IsStream, Timeout: opts.Timeout, ResponseHeaderTimeout: opts.ResponseHeaderTimeout,
		ExtendedHeaderTimeout: opts.ExtendedHeaderTimeout,
		InsecureSkipVerify:    opts.InsecureSkipVerify, ProxyURL: opts.ProxyURL,
	})
	if err != nil {
		if req.Body != nil {
			err = errors.Join(err, req.Body.Close())
		}
		return nil, fmt.Errorf("%w: %w", ErrClientSetup, err)
	}

	// 流式请求或 SSE 端点强制 Accept-Encoding: identity，防止上游压缩 SSE 流；
	// 普通非流式请求保持清空，由 Go Transport 自动添加 gzip 并处理。
	if ShouldForceIdentityEncoding(req, opts.IsStream) {
		req.Header.Set("Accept-Encoding", "identity")
	}

	// 阶段控制随请求 context 传到 resp.Request，协议层无需穿透后续的正文包装。
	var idleControl *StreamIdleControl
	if opts.IsStream && opts.StreamIdleTimeout > 0 && opts.StreamContentIdleTimeout > 0 {
		idleControl = newStreamIdleControl()
		req = req.WithContext(withStreamIdleControl(req.Context(), idleControl))
	}

	resp, err := sendWithAdmission(client, req, opts.ClassifyRateLimit)
	if err != nil {
		return nil, err
	}

	// 流式响应：包装 body 为带空闲超时的 reader，检测"TCP 通但流中挂起"的上游。
	if opts.IsStream && resp != nil && resp.Body != nil {
		resp.Body = newIdleTimeoutReader(resp.Body, opts.StreamIdleTimeout, opts.StreamContentIdleTimeout, idleControl, opts.StreamLabel)
	}
	return resp, nil
}

// PrepareInferenceHeaders 按实际上游协议处理身份；只对显式绑定的推理请求生效。
func PrepareInferenceHeaders(req *http.Request, stream bool) {
	candidate, bound := upstreamcontrol.CandidateFromContext(req.Context())
	if !bound {
		return
	}
	req.Header = upstreamreq.PrepareUpstreamHeadersInPlace(req.Header, req.URL.Host)
	upstreamreq.PrepareTargetIdentity(req.Header, candidate.Identity.Protocol, candidate.Compatibility, candidate.IdentityKind)
	if candidate.Compatibility {
		// 显式身份与上游协议可能不同（跨协议伪装），优先按身份类型注入；
		// 未携带身份的调用方回退协议匹配，并复用请求上下文中的不可变伪装快照。
		disguise := upstreamreq.DisguiseSnapshotFromContext(req.Context())
		switch candidate.IdentityKind {
		case upstreamreq.IdentityKindClaude:
			disguise.ApplyClaudeCodeDisguise(req.Header, stream)
		case upstreamreq.IdentityKindCodex:
			disguise.ApplyCodexDisguise(req.Header, stream)
		case upstreamreq.IdentityKindAntigravity:
			upstreamreq.FinalizeAntigravityHeaders(req, stream)
		case upstreamreq.IdentityKindOpenCode:
			disguise.ApplyOpenCodeDisguise(req.Header, stream)
		default:
			switch candidate.Identity.Protocol {
			case "claude":
				disguise.ApplyClaudeCodeDisguise(req.Header, stream)
			case "responses":
				disguise.ApplyCodexDisguise(req.Header, stream)
			}
		}
	}
	// 下游留下的其他认证头一律剥除；已有上游认证按目标协议保留。
	switch candidate.Identity.Protocol {
	case "gemini":
		req.Header.Del("Authorization")
		req.Header.Del("X-Api-Key")
	default:
		req.Header.Del("X-Goog-Api-Key")
		if candidate.Identity.Protocol != "claude" && candidate.Identity.Protocol != "" {
			if req.Header.Get("Authorization") == "" && req.Header.Get("X-Api-Key") != "" {
				req.Header.Set("Authorization", "Bearer "+req.Header.Get("X-Api-Key"))
			}
			req.Header.Del("X-Api-Key")
		}
	}
}

// SendForUpstream 是辅助推理的入口；模型目录等管理查询仍直接使用自己的客户端。
func SendForUpstream(req *http.Request, timeout time.Duration, cfgManager *config.ConfigManager, upstream *config.UpstreamConfig, apiKey string) (*http.Response, error) {
	proxyURL, err := cfgManager.ResolveUpstreamProxyURL(upstream)
	if err != nil {
		if req.Body != nil {
			err = errors.Join(err, req.Body.Close())
		}
		return nil, fmt.Errorf("%w: %w", ErrClientSetup, err)
	}
	ctx := cfgManager.UpstreamRequestContext(upstreamcontrol.WithScope(req.Context()), upstream, apiKey)
	return Send(req.WithContext(ctx), SendOptions{
		Timeout: timeout, ResponseHeaderTimeout: time.Duration(cfgManager.GetGatewaySettings().ResponseHeaderTimeout) * time.Second,
		ProxyURL: proxyURL, InsecureSkipVerify: upstream.InsecureSkipVerify,
	})
}

func sendWithAdmission(client *http.Client, req *http.Request, classifyRateLimit bool) (*http.Response, error) {
	lease, waited, attempts, err := upstreamcontrol.AcquireRequest(req.Context())
	if err == nil {
		err = req.Context().Err()
	}
	if attempts > 0 || err != nil {
		notifyAdmissionEvent(AdmissionEvent{
			Ctx:      req.Context(),
			Waited:   waited,
			Attempts: attempts,
			Err:      err,
		})
	}
	if err != nil {
		lease.Release()
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	notifySendObserver(req.Context())
	started := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		lease.Release()
		return nil, err
	}
	notifyResponseHeadersObserver(req.Context(), time.Since(started))
	if lease != nil && resp.StatusCode == http.StatusTooManyRequests {
		if classifyRateLimit && resp.Body != nil {
			deferRateLimit(req, resp, lease)
			return resp, nil
		}
		// 辅助调用不按正文调整冷却，保留原始等待；后续日志分类不参与准入结算。
		lease.RecordRateLimit(resp.Header.Get("Retry-After"), time.Now(), true)
	} else {
		lease.RecordResponse(resp.StatusCode, resp.Header)
	}
	if lease != nil && resp.Body != nil {
		resp.Body = newAdmissionBody(req.Context(), resp.Body, lease, nil)
	} else {
		lease.Release()
	}
	return resp, nil
}
