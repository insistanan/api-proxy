package httpclient

import (
	"bytes"
	"compress/gzip"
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
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/codec"
	"insistanan/api-proxy/internal/protocol/types"
)

type transportTimeout string

func (e transportTimeout) Error() string { return string(e) }
func (transportTimeout) Timeout() bool   { return true }
func (transportTimeout) Temporary() bool { return true }

func TestSendErrorType_PreservesPhaseAcrossRedaction(t *testing.T) {
	v4 := &net.OpError{Op: "dial", Net: "tcp4", Err: syscall.ECONNREFUSED}
	v6 := &net.OpError{Op: "dial", Net: "tcp6", Err: &net.DNSError{Err: "no IPv6 address"}}
	for _, tc := range []struct {
		want string
		err  error
	}{
		{"connect_failed", fmt.Errorf("IPv4: %w; IPv6: %w", v4, v6)},
		{"dns_error", v6},
		{"dns_timeout", &net.DNSError{IsTimeout: true}},
		{"proxy_connect", &net.OpError{Op: "proxyconnect", Err: v4}},
		{"connect_timeout", &net.OpError{Op: "dial", Err: context.DeadlineExceeded}},
		{"configuration_error", errors.Join(ErrClientSetup, io.EOF)},
		{"queue_timeout", errors.Join(upstreamcontrol.ErrSkipped, upstreamcontrol.ErrQueueTimeout)},
		{"queue_cooldown", upstreamcontrol.ErrCooldown},
		{"client_cancelled", context.Canceled},
		{"tls_certificate", &tls.CertificateVerificationError{Err: errors.New("certificate rejected")}},
		{"tls_handshake_timeout", transportTimeout("net/http: TLS handshake timeout")},
		{"tls_handshake_timeout", fmt.Errorf("%w: %w", errProxyTLS, context.DeadlineExceeded)},
		{"response_header_timeout", transportTimeout("net/http: timeout awaiting response headers")},
		{"request_timeout", context.DeadlineExceeded},
		{"upload_failed", &net.OpError{Op: "write", Err: io.ErrClosedPipe}},
		{"connection_reset", &net.OpError{Op: "read", Err: syscall.ECONNRESET}},
		{"connection_closed", io.EOF},
		{"send_failed", errors.New("net/http: TLS handshake timeout")},
	} {
		t.Run(tc.want, func(t *testing.T) {
			err := &url.Error{Op: "Post", URL: "https://example.test/?query=fixture", Err: tc.err}
			redacted := upstreamreq.RedactError(err, nil)
			require.NotContains(t, redacted.Error(), "fixture")
			require.Equal(t, tc.want, SendErrorType(redacted))
		})
	}
}

func TestIsTimeout_DualStackDial(t *testing.T) {
	v4 := &net.OpError{Op: "dial", Net: "tcp4", Err: &net.DNSError{IsTimeout: true}}
	v6 := &net.OpError{Op: "dial", Net: "tcp6", Err: syscall.ECONNREFUSED}
	err := &url.Error{Op: "Post", Err: fmt.Errorf("IPv4: %w; IPv6: %w", v4, v6)}
	require.True(t, IsTimeout(err))
	require.Equal(t, "dns_timeout", SendErrorType(err))
}

func TestHeaderTimeout_PhaseChangeDoesNotRenewBudget(t *testing.T) {
	for _, phase := range []string{"dns_timeout", "tls_handshake_timeout"} {
		t.Run(phase, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				transport := &responseHeaderTransport{timeout: time.Second, inner: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					trace := httptrace.ContextClientTrace(req.Context())
					time.Sleep(750 * time.Millisecond)
					trace.DNSStart(httptrace.DNSStartInfo{})
					if phase == "tls_handshake_timeout" {
						trace.DNSDone(httptrace.DNSDoneInfo{})
						trace.TLSHandshakeStart()
					}
					<-req.Context().Done()
					return nil, req.Context().Err()
				})}
				req, err := http.NewRequest(http.MethodGet, "https://example.test", nil)
				require.NoError(t, err)
				start := time.Now()
				_, err = transport.RoundTrip(req)
				require.ErrorIs(t, err, ErrResponseHeaderTimeout)
				require.Equal(t, phase, SendErrorType(err))
				require.Equal(t, time.Second, time.Since(start))
			})
		})
	}
}

func TestReadRejectionType_RequiresCompleteBoundedEvidence(t *testing.T) {
	const quota = `{"error":{"code":"insufficient_quota"}}`
	for _, tc := range []struct {
		name string
		body io.Reader
		want string
	}{
		{"完整正文", strings.NewReader(quota), "quota"},
		{"未识别", strings.NewReader(`{"error":{"message":"quota limit"}}`), "rate_limit"},
		{"超出观测预算", strings.NewReader(quota + strings.Repeat(" ", 64<<10)), "rate_limit"},
		{"读取中断", io.MultiReader(strings.NewReader(quota), interruptedRead{io.ErrUnexpectedEOF}), "response_truncated"},
		{"调用方取消观测", io.MultiReader(strings.NewReader(quota), interruptedRead{context.Canceled}), "rate_limit"},
		{"调用期限先到", io.MultiReader(strings.NewReader(quota), interruptedRead{context.DeadlineExceeded}), "rate_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			resp := &http.Response{StatusCode: http.StatusTooManyRequests, ContentLength: -1, Body: io.NopCloser(tc.body)}
			defer resp.Body.Close()
			require.Equal(t, tc.want, ReadRejectionType(ctx, resp, cancel))
			require.NoError(t, ctx.Err())
		})
	}
}

func TestReadRejectionType_CompressionAndObservationLimits(t *testing.T) {
	const quota = `{"error":{"code":"insufficient_quota"}}`
	compress := func(text string) []byte {
		t.Helper()
		var buf bytes.Buffer
		writer := gzip.NewWriter(&buf)
		_, err := io.WriteString(writer, text)
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		return buf.Bytes()
	}
	for _, tc := range []struct {
		name, encoding, mediaType string
		body                      []byte
		want                      string
	}{
		{"压缩错误信封", "gzip", "application/json", compress(quota), "quota"},
		{"漏写压缩头", "", "application/json", compress(quota), "quota"},
		{"展开后超限", "gzip", "application/json", compress(quota + strings.Repeat(" ", 64<<10)), "rate_limit"},
		{"压缩数据损坏", "gzip", "application/json", []byte(quota), "decode_response"},
		{"未知编码", "unknown", "application/json", []byte(quota), "unsupported_encoding"},
		{"流式错误不读取", "", "text/event-stream; charset=utf-8", []byte(quota), "rate_limit"},
		{"已知长度超限不读取", "", "application/json", bytes.Repeat([]byte{'x'}, 64<<10+1), "rate_limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := bytes.NewReader(tc.body)
			resp := &http.Response{StatusCode: http.StatusTooManyRequests, Header: make(http.Header), Body: io.NopCloser(reader), ContentLength: reader.Size()}
			defer resp.Body.Close()
			resp.Header.Set("Content-Encoding", tc.encoding)
			resp.Header.Set("Content-Type", tc.mediaType)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			require.Equal(t, tc.want, ReadRejectionType(ctx, resp, cancel))
			require.NoError(t, ctx.Err())
			if tc.mediaType != "application/json" || len(tc.body) > 64<<10 {
				require.Equal(t, len(tc.body), reader.Len())
			}
		})
	}
}

func TestReadRejectionType_AdmissionClosePreservesHTTPRejection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		id := upstreamcontrol.NewIdentity("https://example.test", "embeddings", "test-key")
		controller := upstreamcontrol.NewController()
		controller.Reconcile(map[upstreamcontrol.Identity]int{id: 1})
		ctx, cancel := context.WithCancel(upstreamcontrol.WithScope(t.Context()))
		defer cancel()
		req, err := http.NewRequestWithContext(upstreamcontrol.WithCandidate(ctx, controller, id, false, ""), http.MethodGet, "https://example.test", nil)
		require.NoError(t, err)
		reader, writer := io.Pipe()
		defer writer.Close()
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{Request: r, StatusCode: http.StatusForbidden, ContentLength: -1, Body: reader}, nil
		})}
		resp, err := sendWithAdmission(client, req, false)
		require.NoError(t, err)
		defer resp.Body.Close()
		// 只取消请求，由准入层关闭正在读取的管道。底层返回 io.ErrClosedPipe 而非 context.Canceled。
		time.AfterFunc(time.Millisecond, cancel)
		started := time.Now()
		require.Equal(t, "upstream_forbidden", ReadRejectionType(ctx, resp, cancel))
		require.Equal(t, time.Millisecond, time.Since(started))
		lease, waited, err := controller.Acquire(t.Context(), id)
		require.NoError(t, err)
		defer lease.Release()
		require.Zero(t, waited)
	})
}

func TestReadRejectionType_StopsWaitingForBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		defer reader.Close()
		defer writer.Close()
		resp := &http.Response{StatusCode: http.StatusForbidden, ContentLength: -1, Body: reader}
		started := time.Now()
		reason := ReadRejectionType(t.Context(), resp, func() { _ = writer.CloseWithError(context.Canceled) })
		require.Equal(t, "upstream_forbidden", reason)
		require.Less(t, time.Since(started), time.Second)
	})
}

func TestContextFailure_DeadlineIsNotClientCancellation(t *testing.T) {
	for _, tc := range []struct {
		err            error
		upstreamStatus int
		status, reason string
	}{
		{context.Canceled, 0, "cancelled", "client_cancelled"},
		{context.Canceled, 200, "cancelled", "client_cancelled"},
		{context.DeadlineExceeded, 0, "failed", "request_timeout"},
		{context.DeadlineExceeded, 200, "failed", "response_read_timeout"},
	} {
		status, reason := ContextFailure(tc.err, tc.upstreamStatus)
		require.Equal(t, tc.status, status)
		require.Equal(t, tc.reason, reason)
	}
}

func TestBodyErrorType_PrioritizesProtocolEvidence(t *testing.T) {
	payload := `{"type":"response.failed","response":{"error":{"message":"` + strings.Repeat("x", 3000) + `","code":"insufficient_quota"}}}`
	failure := codec.FailedEvent("failure: ", payload)
	require.NotContains(t, failure.Error(), "insufficient_quota")
	for _, tc := range []struct {
		want string
		err  error
	}{
		{"stream_incomplete", codec.CheckStreamCompletion(t.Context(), false, io.EOF)},
		{"sse_truncated", errors.Join(codec.ErrTruncatedEvent, io.ErrUnexpectedEOF)},
		{"stream_idle_timeout", errors.Join(codec.ErrTruncatedEvent, ErrStreamIdleTimeout)},
		{"sse_invalid", errors.Join(codec.ErrResponseConversion, codec.ErrInvalidEvent)},
		{"stream_read_failed", streamReadError{io.ErrUnexpectedEOF}},
		{"connection_reset", streamReadError{syscall.ECONNRESET}},
		{"response_truncated", io.ErrUnexpectedEOF},
		{"response_read_timeout", context.DeadlineExceeded},
		{"response_too_large", codec.ErrDecompressedBodyTooLarge},
		{"response_too_large", errors.Join(codec.ErrResponseLimit, codec.ErrTruncatedEvent)},
		{"response_too_large", errors.Join(codec.ErrResponseLimit, codec.ErrStreamIncomplete)},
		{"decode_response", errors.Join(codec.ErrResponseDecode, io.ErrUnexpectedEOF)},
		{"unsupported_encoding", errors.Join(codec.ErrResponseDecode, codec.ErrUnsupportedContentEncoding)},
		{"invalid_response", errors.Join(codec.ErrResponseConversion, codec.ErrInvalidResponse)},
		{"response_conversion", codec.ErrResponseConversion},
		{"response_conversion", errors.Join(codec.ErrInvalidEvent, &types.UnsupportedProtocolError{Err: errors.New("unsupported part")})},
		{"quota", failure},
		{"error_envelope", &codec.ResponseEnvelopeError{Payload: []byte(`{"error":{}}`), Err: codec.ErrInvalidResponse}},
		{"stream_error", &codec.StreamEventError{Payload: `{"type":"error"}`}},
		{"response_processing", errors.New("unexpected EOF")},
	} {
		t.Run(tc.want, func(t *testing.T) {
			require.Equal(t, tc.want, BodyErrorType(fmt.Errorf("deliver: %w", tc.err), "response_processing"))
		})
	}
}
