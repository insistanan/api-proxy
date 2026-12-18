package httpclient

import (
	"context"
	"io"
	"net/http"
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
)

type rateLimitKey struct{}

type pendingRateLimit struct {
	retryAfter string
	receivedAt time.Time
}

// 只在代理需要解压并分类 429 正文时延后结算。响应请求携带本次名额，避免穿透日志和空闲超时包装。
func deferRateLimit(req *http.Request, resp *http.Response, lease *upstreamcontrol.Lease) {
	pending := &pendingRateLimit{retryAfter: resp.Header.Get("Retry-After"), receivedAt: time.Now()}
	body := newAdmissionBody(req.Context(), resp.Body, lease, pending)
	resp.Body = body
	resp.Request = req.WithContext(context.WithValue(req.Context(), rateLimitKey{}, body))
}

// FinishRateLimit 在读完且解压成功后调用；提前取消或读失败时 Close 保留完整等待。
func FinishRateLimit(resp *http.Response, modelCapacity bool) error {
	if resp == nil || resp.Request == nil {
		return nil
	}
	body, _ := resp.Request.Context().Value(rateLimitKey{}).(*admissionBody)
	if body == nil {
		return nil
	}
	return body.finish(modelCapacity)
}

// admissionBody 持有名额直到 EOF、Close 或取消后的网络收尾，恰好释放一次。
type admissionBody struct {
	body     io.ReadCloser
	lease    *upstreamcontrol.Lease
	pending  *pendingRateLimit
	once     sync.Once
	err      error
	mu       sync.Mutex
	stop     func() bool
	finished bool
}

func newAdmissionBody(ctx context.Context, body io.ReadCloser, lease *upstreamcontrol.Lease, pending *pendingRateLimit) *admissionBody {
	wrapped := &admissionBody{body: body, lease: lease, pending: pending}
	stop := context.AfterFunc(ctx, func() { _ = wrapped.Close() })
	wrapped.mu.Lock()
	if wrapped.finished {
		stop()
	} else {
		wrapped.stop = stop
	}
	wrapped.mu.Unlock()
	return wrapped
}

func (b *admissionBody) Read(p []byte) (int, error) {
	n, err := b.body.Read(p)
	// 429 的 EOF 后还要解压正文才能区分限流和满载。
	if err != nil && (b.pending == nil || err != io.EOF) {
		_ = b.Close()
	}
	return n, err
}

func (b *admissionBody) Close() error { return b.finish(true) }

func (b *admissionBody) finish(preserveWait bool) error {
	b.once.Do(func() {
		if b.pending != nil {
			b.lease.RecordRateLimit(b.pending.retryAfter, b.pending.receivedAt, preserveWait)
		}
		b.err = b.body.Close()
		b.lease.Release()
		b.mu.Lock()
		b.finished = true
		if b.stop != nil {
			b.stop()
		}
		b.mu.Unlock()
	})
	return b.err
}
