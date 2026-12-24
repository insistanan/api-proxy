package streams

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/middleware"
)

type forwardingBody struct {
	io.Reader
	closed atomic.Int32
}

func (b *forwardingBody) Close() error {
	b.closed.Add(1)
	return nil
}

func TestForwardUpstreamResponseBody_LeavesCloseToAttempt(t *testing.T) {
	for _, tc := range []struct {
		name    string
		readErr error
	}{
		{"正常", io.EOF}, {"读取失败", io.ErrUnexpectedEOF},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &common.Context{Writer: middleware.Track(httptest.NewRecorder()), Request: httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)}
			r, w := io.Pipe()
			defer r.Close()
			require.NoError(t, w.CloseWithError(tc.readErr))
			body := &forwardingBody{Reader: io.MultiReader(strings.NewReader("{}"), r)}
			resp := &http.Response{StatusCode: http.StatusOK, Body: body, Header: make(http.Header)}
			err := ForwardUpstreamResponseBody(c, resp, "application/json", false)
			if errors.Is(tc.readErr, io.EOF) {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, tc.readErr)
			}
			require.Zero(t, body.closed.Load())
			require.NoError(t, resp.Body.Close())
			require.EqualValues(t, 1, body.closed.Load())
		})
	}
}

func TestForwardUpstreamResponseBody_CancelUnblocksRead(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := &common.Context{Writer: middleware.Track(httptest.NewRecorder()), Request: httptest.NewRequestWithContext(ctx, http.MethodPost, "/v1/images/generations", nil)}
	r, w := io.Pipe()
	defer w.Close()
	defer r.Close()
	resp := &http.Response{StatusCode: http.StatusOK, Body: r, Header: make(http.Header)}
	done := make(chan error, 1)
	go func() { done <- ForwardUpstreamResponseBody(c, resp, "application/json", false) }()
	_, err := w.Write([]byte("{"))
	require.NoError(t, err)
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("取消未中断上游读取")
	}
}
