package logger

import (
	"context"
	"encoding/json"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/logbody"
	"io"
	"net/http"
	"sync"

	"github.com/google/uuid"
)

type requestIDContextKey struct{}
type attemptIDContextKey struct{}

func ContextWithAttemptID(ctx context.Context, attemptID string) context.Context {
	return context.WithValue(ctx, attemptIDContextKey{}, attemptID)
}

func AttemptIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(attemptIDContextKey{}).(string)
	return id
}

func NewRequestID() string {
	return uuid.NewString()
}

func ContextWithRequestID(ctx context.Context, requestID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if requestID == "" {
		return ctx
	}
	return context.WithValue(ctx, requestIDContextKey{}, requestID)
}

func RequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	value := ctx.Value(requestIDContextKey{})
	requestID, _ := value.(string)
	return requestID
}

func RecordTraffic(entry TrafficLog) {
	store := Default()
	if store == nil {
		return
	}
	// RecordTraffic 会直接报告存储错误，不能再经标准 log 回写失败的队列。
	//nolint:errcheck // 内部已直接报告存储错误，不可回写日志队列
	_ = store.RecordTraffic(entry)
}

func RecordStreamSynth(ctx context.Context, apiType string, body string, truncated bool) {
	if body == "" {
		return
	}
	RecordTrafficContext(ctx, TrafficLog{
		RequestID: RequestIDFromContext(ctx),
		AttemptID: AttemptIDFromContext(ctx),
		Phase:     PhaseStreamSynth,
		APIType:   apiType,
		Body:      body,
		Stream:    true,
		Truncated: truncated,
	})
}

func MaskedHeaderJSON(header http.Header) string {
	if header == nil {
		return ""
	}
	if len(header) == 0 {
		return "{}"
	}
	masked := make(map[string]string, len(header))
	for key, values := range header {
		if len(values) > 0 {
			masked[key] = codec.MaskSensitiveHeaderValue(key, values[0])
		}
	}
	encoded, err := json.Marshal(masked)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func CaptureResponseBody(inner io.ReadCloser, entry TrafficLog) io.ReadCloser {
	if inner == nil {
		return inner
	}
	limit := logbody.MaxBodyBytes
	if entry.capture != nil {
		limit = entry.capture.BodyLimit
		if entry.capture.BodyState(true) != "" {
			limit = 0
		}
	}
	return &responseCapture{
		inner:     inner,
		entry:     entry,
		remaining: limit,
	}
}

type responseCapture struct {
	inner     io.ReadCloser
	entry     TrafficLog
	mu        sync.Mutex
	buf       []byte
	remaining int
	closed    bool
	once      sync.Once
	closeErr  error
}

func (c *responseCapture) Read(p []byte) (int, error) {
	n, err := c.inner.Read(p)
	if n > 0 {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.closed {
			return n, err
		}
		c.entry.OriginalBytes += n
		if c.remaining > 0 {
			take := n
			if take > c.remaining {
				take = c.remaining
			}
			if c.buf == nil && take > 0 {
				initCap := min(c.remaining, max(take, 4096))
				c.buf = make([]byte, 0, initCap)
			}
			c.buf = append(c.buf, p[:take]...)
			c.remaining -= take
			if take < n {
				c.entry.Truncated = true
			}
		} else {
			c.entry.Truncated = true
		}
	}
	return n, err
}

func (c *responseCapture) Close() error {
	c.once.Do(func() {
		// 先打断网络读取；日志背压不能阻止人工否决关闭上游连接。
		if c.inner != nil {
			c.closeErr = c.inner.Close()
		}
		c.mu.Lock()
		c.closed = true
		entry := c.entry
		entry.Phase = PhaseUpstreamResponse
		if len(c.buf) > 0 {
			entry.Body = string(c.buf)
		}
		c.buf = nil
		c.mu.Unlock()
		RecordTraffic(entry)
	})
	return c.closeErr
}
