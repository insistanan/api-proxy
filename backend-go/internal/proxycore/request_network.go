package proxycore

import (
	"crypto/tls"
	"log"
	"net/http"
	"net/http/httptrace"
	"sync"
	"time"

	"insistanan/api-proxy/internal/storage/logger"
)

// httptrace 的回调可能晚于请求返回，复用连接也可能和后台拨号同时发生。
type networkTrace struct {
	mu                             sync.Mutex
	phase                          string
	reused                         bool
	idle                           time.Duration
	family                         string
	dns, tcp, tls, upload, headers networkSpan
}

type networkSpan struct {
	start time.Time
	total time.Duration
	count int
}

func (s *networkSpan) begin(now time.Time) {
	s.start = now
	s.count++
}

func (s *networkSpan) finish(now time.Time) {
	if !s.start.IsZero() {
		s.total += now.Sub(s.start)
		s.start = time.Time{}
	}
}

func (s networkSpan) elapsed(now time.Time) string {
	if s.count == 0 {
		return "-"
	}
	if !s.start.IsZero() {
		return (s.total + now.Sub(s.start)).Round(time.Microsecond).String() + "（未完成）"
	}
	return s.total.Round(time.Microsecond).String()
}

func (t *networkTrace) attach(req *http.Request) *http.Request {
	trace := &httptrace.ClientTrace{
		GetConn: func(string) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.phase = "获取连接"
			t.upload, t.headers = networkSpan{}, networkSpan{}
			t.reused = false
			t.idle = 0
		},
		DNSStart:          func(httptrace.DNSStartInfo) { t.begin("DNS", &t.dns) },
		DNSDone:           func(info httptrace.DNSDoneInfo) { t.end(&t.dns, info.Err) },
		ConnectStart:      func(network, _ string) { t.begin(network, &t.tcp) },
		ConnectDone:       func(_, _ string, err error) { t.end(&t.tcp, err) },
		TLSHandshakeStart: func() { t.begin("TLS", &t.tls) },
		TLSHandshakeDone:  func(_ tls.ConnectionState, err error) { t.end(&t.tls, err) },
		GotConn: func(info httptrace.GotConnInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			t.reused = info.Reused
			t.idle = info.IdleTime
			// 连接池可能先于并行拨号返回连接，不能把后台建连时间算到上传阶段。
			now := time.Now()
			t.dns.finish(now)
			t.tcp.finish(now)
			t.tls.finish(now)
			t.phase = "上传请求"
			t.upload.begin(now)
		},
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			t.mu.Lock()
			defer t.mu.Unlock()
			now := time.Now()
			t.upload.finish(now)
			if info.Err == nil {
				t.phase = "等待响应头"
				t.headers.begin(now)
			}
		},
	}
	return req.WithContext(httptrace.WithClientTrace(req.Context(), trace))
}

func (t *networkTrace) begin(phase string, span *networkSpan) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.upload.count != 0 {
		return
	}
	t.phase = phase
	if span == &t.tcp {
		t.family = phase
	}
	span.begin(time.Now())
}

func (t *networkTrace) end(span *networkSpan, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.upload.count == 0 {
		span.finish(time.Now())
		if err == nil {
			t.phase = "等待连接就绪"
		}
	}
}

func (t *networkTrace) record(req *http.Request, resp *http.Response, apiType string, proxy bool) {
	t.mu.Lock()
	now := time.Now()
	phase, reused, idle, family := t.phase, t.reused, t.idle, t.family
	dns, tcp, handshake, upload, headers := t.dns, t.tcp, t.tls, t.upload, t.headers
	t.mu.Unlock()
	if phase == "" {
		return // 准入或配置阶段结束，尚未进入网络传输。
	}
	mode := "直连"
	if proxy {
		mode = "代理"
	}
	protocol := "-"
	if resp != nil {
		phase, protocol = "收到响应头", resp.Proto
		headers.finish(now)
	}
	if family == "" {
		family = "-"
	}
	log.Printf("[%s-Network] attemptId=%s 出站=%s 阶段=%s 协议=%s 复用=%t 空闲=%s DNS=%s 拨号次数=%d 最后拨号=%s TCP=%s TLS=%s 上传=%s 等待响应头=%s",
		apiType, logger.AttemptIDFromContext(req.Context()), mode, phase, protocol, reused, idle.Round(time.Millisecond),
		dns.elapsed(now), tcp.count, family, tcp.elapsed(now), handshake.elapsed(now), upload.elapsed(now), headers.elapsed(now))
}
