package httpclient

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
)

func TestHeaderTimeout_CancelsBlockedSendAndReleasesAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := upstreamcontrol.NewIdentity("https://example.com", "responses", "key")
		controller := upstreamcontrol.NewController()
		controller.Reconcile(map[upstreamcontrol.Identity]int{id: 1})
		ctx := upstreamcontrol.WithCandidate(upstreamcontrol.WithScope(context.Background()), controller, id, false, "")
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://example.com", strings.NewReader("large upload"))
		require.NoError(t, err)
		client := &http.Client{Transport: &responseHeaderTransport{timeout: time.Second, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			// 模拟传输尚未写完请求体；单靠 http.Transport.ResponseHeaderTimeout 无法覆盖此阶段。
			defer req.Body.Close()
			<-req.Context().Done()
			return nil, req.Context().Err()
		})}}
		response, err := sendWithAdmission(client, request, false)
		require.Nil(t, response)
		require.ErrorIs(t, err, ErrResponseHeaderTimeout)
		require.ErrorContains(t, err, "获取连接")
		require.Equal(t, "connect_timeout", SendErrorType(err))
		require.NotContains(t, err.Error(), "上传停滞")
		var timeout net.Error
		require.ErrorAs(t, err, &timeout)
		require.True(t, timeout.Timeout())
		require.NoError(t, ctx.Err(), "阶段超时不能取消入站请求")
		lease, waited, err := controller.Acquire(ctx, id)
		require.NoError(t, err)
		require.Zero(t, waited, "失败发送必须归还名额")
		lease.Release()
	})
}

func TestHeaderTimeout_StopsAtHeadersAndKeepsStreamContextAlive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var upstreamContext context.Context
		transport := &responseHeaderTransport{timeout: time.Second, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			upstreamContext = req.Context()
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("data: result\n\n")), Request: req}, nil
		})}
		request, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		response, err := transport.RoundTrip(request)
		require.NoError(t, err)
		time.Sleep(2 * time.Second) // synctest 虚拟时间，不等待真实时钟。
		require.NoError(t, upstreamContext.Err())
		body, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		require.Equal(t, "data: result\n\n", string(body))
		require.ErrorIs(t, upstreamContext.Err(), context.Canceled, "EOF 后应释放子 context")
		require.NoError(t, response.Body.Close())
	})
}

func TestHeaderTimeout_CloseWithoutReadingReleasesStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var upstreamContext context.Context
		reader, writer := io.Pipe()
		defer writer.Close()
		transport := &responseHeaderTransport{timeout: time.Second, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			upstreamContext = req.Context()
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: reader, Request: req}, nil
		})}
		request, err := http.NewRequest(http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		response, err := transport.RoundTrip(request)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
		require.NoError(t, response.Body.Close(), "重复关闭不应重复释放资源")
		require.ErrorIs(t, upstreamContext.Err(), context.Canceled)
		_, err = writer.Write([]byte("late data"))
		require.ErrorIs(t, err, io.ErrClosedPipe, "未读取正文也必须关闭底层流")
		require.NoError(t, request.Context().Err(), "关闭正文不能取消入站请求")
	})
}

// pacedBody 每次读取前等待 delay，模拟上行带宽很低但持续推进的上传。
type pacedBody struct {
	chunks int
	delay  time.Duration
	stall  <-chan struct{}
}

func (b *pacedBody) Read(p []byte) (int, error) {
	if b.chunks == 0 {
		if b.stall != nil {
			<-b.stall
		}
		return 0, io.EOF
	}
	time.Sleep(b.delay)
	b.chunks--
	p[0] = 'x'
	return 1, nil
}

func (b *pacedBody) Close() error { return nil }

func uploadingTransport(timeout, headerDelay time.Duration) *responseHeaderTransport {
	return &responseHeaderTransport{timeout: timeout, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		uploaded := make(chan error, 1)
		go func() {
			_, err := io.Copy(io.Discard, req.Body)
			uploaded <- err
		}()
		select {
		case err := <-uploaded:
			if err != nil {
				return nil, err
			}
			httptrace.ContextClientTrace(req.Context()).WroteRequest(httptrace.WroteRequestInfo{})
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
		select {
		case <-time.After(headerDelay):
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: req}, nil
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	})}
}

func TestHeaderTimeout_SlowButProgressingUploadIsNotCut(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// 总上传 5 秒，远超 1 秒预算，但每 0.5 秒都有进展；传完后上游 0.8 秒回响应头。
		request, err := http.NewRequest(http.MethodPost, "https://example.com", &pacedBody{chunks: 10, delay: 500 * time.Millisecond})
		require.NoError(t, err)
		request.ContentLength = 10
		response, err := uploadingTransport(time.Second, 800*time.Millisecond).RoundTrip(request)
		require.NoError(t, err)
		require.NoError(t, response.Body.Close())
	})
}

func TestHeaderTimeout_StalledUploadReportsProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		stall := make(chan struct{})
		defer close(stall)
		request, err := http.NewRequest(http.MethodPost, "https://example.com", &pacedBody{chunks: 3, delay: 100 * time.Millisecond, stall: stall})
		require.NoError(t, err)
		request.ContentLength = 10
		_, err = uploadingTransport(time.Second, 0).RoundTrip(request)
		require.ErrorIs(t, err, ErrResponseHeaderTimeout)
		require.Contains(t, err.Error(), "上传停滞于 3/10 字节")
		require.Equal(t, "upload_timeout", SendErrorType(err))
		var timeout net.Error
		require.ErrorAs(t, err, &timeout)
		require.True(t, timeout.Timeout())
	})
}

func TestHeaderTimeout_BudgetRestartsAfterUploadForHeaders(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		request, err := http.NewRequest(http.MethodPost, "https://example.com", &pacedBody{chunks: 2, delay: 100 * time.Millisecond})
		require.NoError(t, err)
		request.ContentLength = 2
		_, err = uploadingTransport(time.Second, 2*time.Second).RoundTrip(request)
		require.ErrorIs(t, err, ErrResponseHeaderTimeout)
		require.ErrorContains(t, err, "等待响应头")
		require.Equal(t, "response_header_timeout", SendErrorType(err))
	})
}

func TestPreferIPv4_DialOrder(t *testing.T) {
	v4Failure := errors.New("v4 unreachable")
	v6Failure := errors.New("v6 unreachable")
	for _, tc := range []struct {
		name         string
		network      string
		failures     map[string]error
		wantNetworks []string
		wantErrs     []error
	}{
		{"IPv4 成功不再尝试 IPv6", "tcp", nil, []string{"tcp4"}, nil},
		{"IPv4 失败回退 IPv6", "tcp", map[string]error{"tcp4": v4Failure}, []string{"tcp4", "tcp6"}, nil},
		{"两族都失败保留两个原因", "tcp", map[string]error{"tcp4": v4Failure, "tcp6": v6Failure}, []string{"tcp4", "tcp6"}, []error{v4Failure, v6Failure}},
		{"显式地址族原样拨号", "tcp6", nil, []string{"tcp6"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var networks []string
			dial := preferIPv4(func(_ context.Context, network, address string) (net.Conn, error) {
				require.Equal(t, "example.com:443", address)
				networks = append(networks, network)
				if err := tc.failures[network]; err != nil {
					return nil, err
				}
				client, server := net.Pipe()
				t.Cleanup(func() { _ = client.Close(); _ = server.Close() })
				return client, nil
			})
			conn, err := dial(context.Background(), tc.network, "example.com:443")
			require.Equal(t, tc.wantNetworks, networks)
			if len(tc.wantErrs) == 0 {
				require.NoError(t, err)
				require.NotNil(t, conn)
				return
			}
			require.Nil(t, conn)
			for _, want := range tc.wantErrs {
				require.ErrorIs(t, err, want)
			}
		})
	}
}

func TestPreferIPv4_CanceledRequestSkipsIPv6(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var networks []string
	dial := preferIPv4(func(ctx context.Context, network, _ string) (net.Conn, error) {
		networks = append(networks, network)
		cancel()
		return nil, ctx.Err()
	})
	_, err := dial(ctx, "tcp", "example.com:443")
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, []string{"tcp4"}, networks)
}

// 请求体读完后还可能在网络缓冲中排队；等待响应头必须从真正写完请求起算。
func TestHeaderTimeout_FinalWriteRestartsHeaderWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		transport := &responseHeaderTransport{timeout: time.Second, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			_, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			time.Sleep(800 * time.Millisecond)
			if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && trace.WroteRequest != nil {
				trace.WroteRequest(httptrace.WroteRequestInfo{})
			}
			select {
			case <-time.After(800 * time.Millisecond):
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Request: req}, nil
			case <-req.Context().Done():
				return nil, req.Context().Err()
			}
		})}
		request, err := http.NewRequest(http.MethodPost, "https://example.com", strings.NewReader("upload"))
		require.NoError(t, err)
		response, err := transport.RoundTrip(request)
		require.NoError(t, err, "上传后的响应头等待预算不能被最后一段网络写入占用")
		require.NoError(t, response.Body.Close())
	})
}

func TestHeaderTimeout_ExpiredCallbackRechecksRecentProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		budget := &headerBudget{timeout: time.Second}
		budget.timer = time.AfterFunc(time.Hour, func() {})
		defer budget.finish()
		time.Sleep(900 * time.Millisecond)
		budget.advance(headerPhaseUpload, 1)
		time.Sleep(100 * time.Millisecond)
		// 旧计时器回调已经排队时，Reset 无法撤回它；回调必须重新检查最近进展。
		budget.expire(cancel)
		require.NoError(t, ctx.Err(), "迟到回调不能取消仍有进展的请求")
	})
}

func BenchmarkHeaderBudgetProgress(b *testing.B) {
	budget := &headerBudget{timeout: time.Hour}
	budget.timer = time.AfterFunc(time.Hour, func() {})
	defer budget.finish()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		budget.advance(headerPhaseUpload, 1024)
	}
}

func TestHeaderTimeout_PropagatesCallerCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		transport := &responseHeaderTransport{timeout: time.Minute, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cancel()
			<-req.Context().Done()
			return nil, req.Context().Err()
		})}
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
		require.NoError(t, err)
		_, err = transport.RoundTrip(request)
		require.ErrorIs(t, err, context.Canceled)
		require.NotErrorIs(t, err, ErrResponseHeaderTimeout)
	})
}
