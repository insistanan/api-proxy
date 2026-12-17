package channels

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
)

type kiloTransport func(*http.Request) *http.Response

func (f kiloTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req), nil
}

func TestReadKiloFreeModels_InterruptedDownload(t *testing.T) {
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.org/models", nil)
	require.NoError(t, err)
	calls := 0
	var firstDeadline time.Time
	client := &http.Client{Transport: kiloTransport(func(r *http.Request) *http.Response {
		calls++
		deadline, ok := r.Context().Deadline()
		require.True(t, ok)
		if calls == 1 {
			firstDeadline = deadline
			partial := strings.NewReader(`{"data":[{"id":"old","isFree":true}]}`)
			body := io.MultiReader(partial, iotest.ErrReader(io.ErrUnexpectedEOF))
			return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}
		}
		require.Equal(t, firstDeadline, deadline)
		require.Equal(t, "identity", r.Header.Get("Accept-Encoding"))
		body := strings.NewReader(`{"data":[{"id":"paid"},{"id":"new","isFree":true}]}`)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(body)}
	})}
	models, err := readKiloFreeModels(client, req)
	require.NoError(t, err)
	require.Equal(t, []string{"new"}, models)
	require.Equal(t, 2, calls)
}

func TestReadKiloFreeModels_FailureBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name    string
		failure error
		calls   int
		message string
	}{
		{"timeout", context.DeadlineExceeded, 1, "超时"},
		{"cancelled", context.Canceled, 1, "取消"},
		{"truncated twice", io.ErrUnexpectedEOF, 2, "中断"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.org/models", nil)
			require.NoError(t, err)
			calls := 0
			client := &http.Client{Transport: kiloTransport(func(*http.Request) *http.Response {
				calls++
				return &http.Response{StatusCode: 200, Body: io.NopCloser(iotest.ErrReader(tc.failure))}
			})}
			models, err := readKiloFreeModels(client, req)
			require.Nil(t, models)
			require.ErrorIs(t, err, tc.failure)
			require.Contains(t, kiloCatalogErrorMessage(err), tc.message)
			require.Equal(t, tc.calls, calls)
		})
	}
}

func TestReadKiloFreeModels_CompressedSizeLimit(t *testing.T) {
	for _, size := range []int{8 << 20, (8 << 20) + 1} {
		const catalog = `{"data":[{"id":"free-model","isFree":true}]}`
		var encoded bytes.Buffer
		writer := gzip.NewWriter(&encoded)
		_, err := io.WriteString(writer, catalog+strings.Repeat(" ", size-len(catalog)))
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://example.org/models", nil)
		require.NoError(t, err)
		calls := 0
		client := &http.Client{Transport: kiloTransport(func(*http.Request) *http.Response {
			calls++
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Encoding": {"gzip"}}, Body: io.NopCloser(&encoded)}
		})}
		models, err := readKiloFreeModels(client, req)
		require.Equal(t, 1, calls)
		if size == 8<<20 {
			require.NoError(t, err)
			require.Equal(t, []string{"free-model"}, models)
		} else {
			require.Error(t, err)
			require.Contains(t, kiloCatalogErrorMessage(err), "8 MiB")
			require.Nil(t, models)
		}
	}
}
