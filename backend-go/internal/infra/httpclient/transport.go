package httpclient

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/infra/config"
)

// 给短时丢包留出恢复窗口。使用出站代理时 TCP 探测只覆盖到代理这一跳。
var upstreamDialer = &net.Dialer{
	Timeout:         30 * time.Second,
	KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: 30 * time.Second, Interval: 10 * time.Second, Count: 3},
}

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// 部分运营商 IPv6 出境线路会在连接建立后中途失联，Happy Eyeballs 只管建连无法规避，
// 因此先走 IPv4；IPv4 无地址或拨号失败且请求未取消时才回退 IPv6。
func preferIPv4(dial dialFunc) dialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" {
			return dial(ctx, network, address)
		}
		conn, v4Err := dial(ctx, "tcp4", address)
		if v4Err == nil {
			return conn, nil
		}
		if ctx.Err() != nil {
			return nil, v4Err
		}
		conn, v6Err := dial(ctx, "tcp6", address)
		if v6Err == nil {
			return conn, nil
		}
		return nil, fmt.Errorf("IPv4 拨号失败: %w; IPv6 拨号失败: %w", v4Err, v6Err)
	}
}

var upstreamDial = preferIPv4(upstreamDialer.DialContext)

// ErrResponseHeaderTimeout 与客户端取消分开，调用方可以识别上游阶段超时。
var ErrResponseHeaderTimeout error = responseHeaderTimeoutError{}

type responseHeaderTimeoutError struct {
	phase       int32
	sent, total int64
}

func (e responseHeaderTimeoutError) Error() string {
	if e.phase == headerPhaseUpload && e.total > 0 && e.sent < e.total {
		return fmt.Sprintf("上游发送至响应头阶段超时（请求体上传停滞于 %d/%d 字节）", e.sent, e.total)
	}
	if e.phase != 0 {
		return fmt.Sprintf("上游发送至响应头阶段超时（%s）", headerPhaseName(e.phase))
	}
	return "上游发送至响应头阶段超时"
}
func (responseHeaderTimeoutError) Timeout() bool   { return true }
func (responseHeaderTimeoutError) Temporary() bool { return true }
func (responseHeaderTimeoutError) Is(target error) bool {
	_, ok := target.(responseHeaderTimeoutError)
	return ok
}

// IsWaitHeaderTimeout 只认流式计时器到期时的阶段，不能用事后到达的写入回调推断。
func IsWaitHeaderTimeout(err error) bool {
	var timeout responseHeaderTimeoutError
	return errors.As(err, &timeout) && timeout.phase == headerPhaseWaitHeader
}

func newTransport(opts ClientOptions) (http.RoundTripper, error) {
	proxy, err := parseProxyURL(opts.ProxyURL)
	if err != nil {
		return nil, err
	}
	// 统一使用 HTTP/1.1；Proxy 为空时不读取系统/环境变量代理，走直连。
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	transport := &http.Transport{
		Protocols: &protocols, DialContext: upstreamDial,
		MaxIdleConns: 100, MaxIdleConnsPerHost: 10, IdleConnTimeout: 90 * time.Second,
		// 上行被大请求体占满时握手包会排队，15 秒容易误判。
		TLSHandshakeTimeout:   30 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: opts.InsecureSkipVerify},
	}
	if proxy != nil {
		transport.Proxy = http.ProxyURL(proxy)
		if proxy.Scheme == "https" {
			transport.DialTLSContext = proxyTLSDialer(opts.InsecureSkipVerify, transport.TLSHandshakeTimeout)
		}
	}
	if opts.IsStream {
		// 流式的响应头预算由 responseHeaderTransport 统一计时，避免两套计时器竞争。
		transport.MaxIdleConns = 200
		transport.MaxIdleConnsPerHost = 20
		transport.IdleConnTimeout = 120 * time.Second
		transport.DisableCompression = true
		return &responseHeaderTransport{inner: transport, timeout: opts.ResponseHeaderTimeout, waitTimeout: opts.ExtendedHeaderTimeout}, nil
	}
	transport.ResponseHeaderTimeout = max(opts.ResponseHeaderTimeout, opts.ExtendedHeaderTimeout)
	return transport, nil
}

var errProxyTLS = errors.New("出站代理 TLS 握手失败")

func proxyTLSDialer(insecure bool, timeout time.Duration) dialFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		conn, err := upstreamDial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		proxy := tls.Client(conn, &tls.Config{ServerName: host, InsecureSkipVerify: insecure, NextProtos: []string{"http/1.1"}})
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		// 自定义拨号时 net/http 的计时从 DialTLSContext 返回后才开始。
		trace := httptrace.ContextClientTrace(ctx)
		if trace != nil && trace.TLSHandshakeStart != nil {
			trace.TLSHandshakeStart()
		}
		err = proxy.HandshakeContext(ctx)
		if trace != nil && trace.TLSHandshakeDone != nil {
			trace.TLSHandshakeDone(proxy.ConnectionState(), err)
		}
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("%w: %w", errProxyTLS, err)
		}
		return proxy, nil
	}
}

func parseProxyURL(rawURL string) (*url.URL, error) {
	if rawURL == "" {
		return nil, nil
	}
	if err := config.ValidateProxyURL(rawURL); err != nil {
		return nil, err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("解析代理地址失败: %w", err)
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	return parsed, nil
}

// responseHeaderTransport 的预算覆盖连接、上传及等待响应头，不包含本地准入排队和流式正文。
// 上行慢时数 MB 请求体的上传本身就可能超过预算，因此上传每有进展就重新计时：
// 停滞超过预算才判超时，传完后再给完整预算等待响应头。
type responseHeaderTransport struct {
	inner       http.RoundTripper
	timeout     time.Duration
	waitTimeout time.Duration
}

func (t *responseHeaderTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(req.Context())
	budget := &headerBudget{timeout: t.timeout, waitTimeout: t.waitTimeout, total: req.ContentLength, start: time.Now()}
	budget.phase.Store(headerPhaseGetConn)
	budget.timer = time.AfterFunc(t.timeout, func() { budget.expire(cancel) })
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		// 细分建连阶段仅用于超时归因，不能重置预算或覆盖已复用连接的上传进展。
		DNSStart: func(httptrace.DNSStartInfo) {
			budget.phase.CompareAndSwap(headerPhaseGetConn, headerPhaseDNS)
		},
		DNSDone: func(httptrace.DNSDoneInfo) {
			budget.phase.CompareAndSwap(headerPhaseDNS, headerPhaseGetConn)
		},
		TLSHandshakeStart: func() {
			budget.phase.CompareAndSwap(headerPhaseGetConn, headerPhaseTLS)
		},
		TLSHandshakeDone: func(tls.ConnectionState, error) {
			budget.phase.CompareAndSwap(headerPhaseTLS, headerPhaseGetConn)
		},
		GotConn: func(httptrace.GotConnInfo) {
			budget.enter(headerPhaseUpload)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				// Body.Read 只是把正文交给 Transport；最后一段还可能等待网络写入。
				// 真正写完后再给完整的响应头等待预算。
				budget.enter(headerPhaseWaitHeader)
			}
		},
	})
	outbound := req.WithContext(ctx)
	if req.Body != nil && req.Body != http.NoBody {
		outbound.Body = &progressBody{ReadCloser: req.Body, budget: budget}
		if req.GetBody != nil {
			// Transport 在连接复用失败时会经 GetBody 重放请求体，重放同样计入进展。
			outbound.GetBody = func() (io.ReadCloser, error) {
				body, err := req.GetBody()
				if err != nil {
					return nil, err
				}
				budget.restart()
				return &progressBody{ReadCloser: body, budget: budget}, nil
			}
		}
	}
	resp, err := t.inner.RoundTrip(outbound)
	// 超时回调与响应头返回只能有一方胜出，避免计时器迟到取消已经交付的流。
	budget.finish()
	if cause := context.Cause(ctx); cause != nil {
		err = cause
	}
	if err != nil {
		cancel(err)
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return nil, err
	}
	resp.Body = &cancelBody{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

const (
	headerPhaseGetConn int32 = iota + 1
	headerPhaseDNS
	headerPhaseTLS
	headerPhaseUpload
	headerPhaseWaitHeader
)

func headerPhaseName(phase int32) string {
	switch phase {
	case headerPhaseDNS:
		return "DNS 解析"
	case headerPhaseTLS:
		return "TLS 握手"
	case headerPhaseUpload:
		return "上传请求"
	case headerPhaseWaitHeader:
		return "等待响应头"
	default:
		return "获取连接"
	}
}

// 阶段切换与到期判定互斥；上传进展只更新时间戳，不逐块加锁或重置计时器。
type headerBudget struct {
	mu               sync.Mutex
	timer            *time.Timer
	timeout          time.Duration
	waitTimeout      time.Duration
	start            time.Time
	total            int64
	phase            atomic.Int32
	sent             atomic.Int64
	lastProgressNano atomic.Int64
	done             atomic.Bool
}

func (b *headerBudget) enter(phase int32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done.Load() {
		return
	}
	b.phase.Store(phase)
	b.lastProgressNano.Store(int64(time.Since(b.start)))
}

func (b *headerBudget) restart() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done.Load() {
		return
	}
	// 连接复用失败后重新建连，不能沿用上一轮已延长的定时器。
	if b.phase.Load() == headerPhaseWaitHeader && b.waitTimeout > b.timeout {
		b.timer.Reset(b.timeout)
	}
	b.sent.Store(0)
	b.phase.Store(headerPhaseGetConn)
	b.lastProgressNano.Store(int64(time.Since(b.start)))
}

func (b *headerBudget) expire(cancel context.CancelCauseFunc) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.done.Load() {
		return
	}
	phase := b.phase.Load()
	timeout := b.timeout
	if phase == headerPhaseWaitHeader {
		timeout = max(timeout, b.waitTimeout)
	}
	elapsed := time.Since(b.start) - time.Duration(b.lastProgressNano.Load())
	if remaining := timeout - elapsed; remaining > 0 {
		b.timer.Reset(remaining)
		return
	}
	b.done.Store(true)
	cancel(responseHeaderTimeoutError{phase: phase, sent: b.sent.Load(), total: b.total})
}

func (b *headerBudget) finish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.done.Store(true)
	b.timer.Stop()
}

type progressBody struct {
	io.ReadCloser
	budget *headerBudget
}

func (b *progressBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 && !b.budget.done.Load() {
		b.budget.sent.Add(int64(n))
		b.budget.lastProgressNano.Store(int64(time.Since(b.budget.start)))
	}
	return n, err
}

func (t *responseHeaderTransport) CloseIdleConnections() {
	if closer, ok := t.inner.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}

// 子 context 必须活到正文结束；仅停止响应头计时不能提前取消成功的 SSE 连接。
type cancelBody struct {
	io.ReadCloser
	cancel context.CancelCauseFunc
	once   sync.Once
	err    error
}

func (b *cancelBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil {
		_ = b.Close()
	}
	return n, err
}

func (b *cancelBody) Close() error {
	b.once.Do(func() {
		b.err = b.ReadCloser.Close()
		b.cancel(nil)
	})
	return b.err
}
