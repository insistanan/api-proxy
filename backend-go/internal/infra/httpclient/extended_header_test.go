package httpclient

import (
	"context"
	"io"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestExtendedHeaderClientIsolation(t *testing.T) {
	manager := NewClientManager()
	defer manager.CloseIdleConnections()
	for _, stream := range []bool{false, true} {
		opts := ClientOptions{IsStream: stream, Timeout: 5 * time.Minute, ResponseHeaderTimeout: 2 * time.Minute}
		ordinary, err := manager.GetClient(opts)
		require.NoError(t, err)
		opts.ExtendedHeaderTimeout = 10 * time.Minute
		extended, err := manager.GetClient(opts)
		require.NoError(t, err)
		require.NotSame(t, ordinary, extended)
		if stream {
			transport := extended.Transport.(*responseHeaderTransport)
			require.Equal(t, 2*time.Minute, transport.timeout)
			require.Equal(t, 10*time.Minute, transport.waitTimeout)
			require.Zero(t, transport.inner.(*http.Transport).ResponseHeaderTimeout)
			require.Zero(t, extended.Timeout)
		} else {
			require.Equal(t, 2*time.Minute, ordinary.Transport.(*http.Transport).ResponseHeaderTimeout)
			require.Equal(t, 10*time.Minute, extended.Transport.(*http.Transport).ResponseHeaderTimeout)
			require.Equal(t, opts.Timeout, extended.Timeout)
		}
	}
}

func TestExtendedHeaderBudgetOnlyAfterUpload(t *testing.T) {
	for _, phase := range []int32{headerPhaseGetConn, headerPhaseDNS, headerPhaseTLS, headerPhaseUpload, headerPhaseWaitHeader} {
		t.Run(headerPhaseName(phase), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				budget := &headerBudget{timeout: 120 * time.Second, waitTimeout: 600 * time.Second, start: time.Now()}
				budget.enter(phase)
				budget.timer = time.AfterFunc(budget.timeout, func() { budget.expire(cancel) })
				defer budget.finish()
				want := budget.timeout
				if phase == headerPhaseUpload {
					time.Sleep(time.Minute)
					body := progressBody{ReadCloser: io.NopCloser(strings.NewReader("a")), budget: budget}
					_, err := body.Read(make([]byte, 1))
					require.NoError(t, err)
					want += time.Minute
				}
				if phase == headerPhaseWaitHeader {
					want = budget.waitTimeout
				}
				<-ctx.Done()
				require.Equal(t, want, time.Since(budget.start))
				require.Equal(t, phase == headerPhaseWaitHeader, IsWaitHeaderTimeout(context.Cause(ctx)))
			})
		})
	}
}

// 测试替身：模拟上传一分钟后收到延迟响应头或一直等到取消。
type headerWaitTestTransport struct {
	writeErr error
	replyIn  time.Duration
}

func (tr headerWaitTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	trace := httptrace.ContextClientTrace(req.Context())
	trace.GotConn(httptrace.GotConnInfo{})
	time.Sleep(time.Minute)
	trace.WroteRequest(httptrace.WroteRequestInfo{Err: tr.writeErr})
	if tr.replyIn > 0 {
		time.Sleep(tr.replyIn)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
	}
	<-req.Context().Done()
	return nil, req.Context().Err()
}

func TestStreamHeaderWait_AcceptsHeadersAfterOrdinaryLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := responseHeaderTransport{
			inner:   headerWaitTestTransport{replyIn: 340 * time.Second},
			timeout: 5 * time.Minute, waitTimeout: 10 * time.Minute,
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://example.test", nil)
		require.NoError(t, err)
		resp, err := transport.RoundTrip(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		time.Sleep(10 * time.Minute)
		require.NoError(t, resp.Request.Context().Err(), "收到响应头后计时器不能再取消正文")
	})
}

func TestStreamHeaderWaitStartsAtSuccessfulWrite(t *testing.T) {
	for _, writeErr := range []error{nil, io.ErrShortWrite} {
		synctest.Test(t, func(t *testing.T) {
			transport := responseHeaderTransport{inner: headerWaitTestTransport{writeErr: writeErr}, timeout: 2 * time.Minute, waitTimeout: 10 * time.Minute}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "https://example.test", nil)
			require.NoError(t, err)
			start := time.Now()
			_, err = transport.RoundTrip(req)
			require.ErrorIs(t, err, ErrResponseHeaderTimeout)
			if writeErr == nil {
				require.True(t, IsWaitHeaderTimeout(err))
				require.Equal(t, 11*time.Minute, time.Since(start))
			} else {
				require.False(t, IsWaitHeaderTimeout(err))
				require.Equal(t, 2*time.Minute, time.Since(start))
			}
		})
	}
}
