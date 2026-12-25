// 流量日志上下文、采集策略与响应正文捕获。

package logger

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/storage/logbody"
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
	values := make(map[string]string, len(header))
	for key, headerValues := range header {
		if len(headerValues) > 0 {
			values[key] = headerValues[0]
		}
	}
	encoded, err := json.Marshal(codec.MaskSensitiveHeaders(values))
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

// StoragePolicy 的保留天数按本地日历日计算，包含今天；预算使用 SQLite 已占用页。
type StoragePolicy struct {
	RuntimeDays int `json:"runtimeDays"`
	CallDays    int `json:"callDays"`
	BodyDays    int `json:"bodyDays"`
	BudgetMB    int `json:"budgetMB"`
}

func DefaultStoragePolicy() StoragePolicy {
	return StoragePolicy{RuntimeDays: 2, CallDays: 2, BodyDays: 2}
}

func (s *Store) storagePolicy() StoragePolicy {
	if s.policyProvider != nil {
		return s.policyProvider()
	}
	return DefaultStoragePolicy()
}

// CapturePolicy 在入口绑定到 context，整个请求（包括重试和流式收尾）复用此值。
type CapturePolicy struct {
	Request   bool
	Response  bool
	Mode      string
	BodyLimit int
	Paused    bool
}

type capturePolicyKey struct{}

func ContextWithCapturePolicy(ctx context.Context, policy CapturePolicy) context.Context {
	return context.WithValue(ctx, capturePolicyKey{}, policy)
}

func CapturePolicyFromContext(ctx context.Context) (CapturePolicy, bool) {
	if ctx == nil {
		return CapturePolicy{}, false
	}
	policy, ok := ctx.Value(capturePolicyKey{}).(CapturePolicy)
	return policy, ok
}

func StreamLogLimit(ctx context.Context, enabled bool) int {
	if !enabled {
		return 0
	}
	if policy, ok := CapturePolicyFromContext(ctx); ok {
		if policy.BodyState(true) != "" {
			return 0
		}
		return min(policy.BodyLimit, logbody.MaxBodyBytes)
	}
	return logbody.MaxBodyBytes
}

func (s *Store) BodyCapturePaused() bool {
	if s == nil {
		return false
	}
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	return s.budgetPaused
}

func (policy CapturePolicy) BodyState(response bool) string {
	if (!response && !policy.Request) || (response && !policy.Response) {
		return "disabled"
	}
	if policy.Mode == "metadata" {
		return "metadata"
	}
	if policy.Paused {
		return "budget"
	}
	return ""
}

func contentPhase(phase string) bool {
	switch phase {
	case PhaseClientRequest, PhaseClientInput, PhaseUpstreamRequest, PhaseUpstreamResponse, PhaseStreamSynth:
		return true
	default:
		return false
	}
}

func (entry TrafficLog) WithCapturePolicy(policy CapturePolicy) TrafficLog {
	entry.capture = &policy
	return entry
}

func RecordTrafficContext(ctx context.Context, entry TrafficLog) {
	if policy, ok := CapturePolicyFromContext(ctx); ok {
		entry = entry.WithCapturePolicy(policy)
	}
	RecordTraffic(entry)
}

func applyCapture(entry TrafficLog) TrafficLog {
	if !contentPhase(entry.Phase) || entry.capture == nil {
		return entry
	}
	response := entry.Phase == PhaseUpstreamResponse || entry.Phase == PhaseStreamSynth
	state := entry.capture.BodyState(response)
	if state != "" {
		entry.Body, entry.HeadersJSON = "", ""
		entry.BodyState, entry.Truncated = state, false
		return entry
	}
	if !entry.bodyPrepared {
		body, original, truncated := logbody.PrepareBodyWithLimit([]byte(entry.Body), entry.capture.BodyLimit)
		entry.Body = body
		if entry.OriginalBytes == 0 {
			entry.OriginalBytes = original
		}
		entry.Truncated = entry.Truncated || truncated
		entry.bodyPrepared = true
	} else if len(entry.Body) > entry.capture.BodyLimit {
		entry.Body = logbody.OmittedBodyWithLimit(entry.OriginalBytes, entry.capture.BodyLimit)
		entry.Truncated = true
	}
	if entry.BodyState == "" && entry.Truncated {
		entry.BodyState = "truncated"
	}
	return entry
}

func retentionCutoffDays(now time.Time, days int) time.Time {
	local := now.In(time.Local)
	year, month, day := local.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.Local).AddDate(0, 0, 1-days)
}

func validateStoragePolicy(policy StoragePolicy) error {
	if policy.RuntimeDays < 1 || policy.RuntimeDays > 365 || policy.CallDays < 1 || policy.CallDays > 365 || policy.BodyDays < 1 || policy.BodyDays > policy.CallDays {
		return fmt.Errorf("日志保留策略无效")
	}
	if policy.BudgetMB != 0 && (policy.BudgetMB < 64 || policy.BudgetMB > 1048576) {
		return fmt.Errorf("日志预算无效")
	}
	return nil
}
