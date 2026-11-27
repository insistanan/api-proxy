package common

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/codec"
)

func TestReadDecodedUpstreamBody_StripsEntityHeadersOnlyAfterDecompression(t *testing.T) {
	plain := &http.Response{Header: http.Header{
		"Content-Encoding": {"identity"},
		"Content-Length":   {"4"},
	}, Body: io.NopCloser(bytes.NewReader([]byte("keep")))}
	body, err := ReadDecodedUpstreamBody(plain, 64)
	require.NoError(t, err)
	require.Equal(t, "keep", string(body))
	require.Equal(t, "identity", plain.Header.Get("Content-Encoding"))
	require.Equal(t, "4", plain.Header.Get("Content-Length"))

	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err = writer.Write([]byte("plain"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	encoded := &http.Response{Header: http.Header{
		"Content-Encoding":  {"gzip"},
		"Content-Length":    {"8"},
		"Transfer-Encoding": {"chunked"},
		"X-Request-Id":      {"kept"},
	}, Body: io.NopCloser(bytes.NewReader(compressed.Bytes()))}
	body, err = ReadDecodedUpstreamBody(encoded, 64)
	require.NoError(t, err)
	require.Equal(t, "plain", string(body))
	require.Empty(t, encoded.Header.Get("Content-Encoding"))
	require.Empty(t, encoded.Header.Get("Content-Length"))
	require.Empty(t, encoded.Header.Get("Transfer-Encoding"))
	require.Equal(t, "kept", encoded.Header.Get("X-Request-Id"))
}

func TestReadDecodedUpstreamBody_PreservesReadAndDecodeErrors(t *testing.T) {
	readErr := errors.New("body closed")
	_, err := ReadDecodedUpstreamBody(&http.Response{Body: io.NopCloser(failingReader{readErr})}, 64)
	require.ErrorIs(t, err, readErr)
	require.ErrorContains(t, err, "读取上游响应失败")

	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err = writer.Write([]byte("oversized"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	headers := http.Header{"Content-Encoding": {"gzip"}, "Content-Length": {"9"}}
	_, err = ReadDecodedUpstreamBody(&http.Response{
		Header: headers,
		Body:   io.NopCloser(bytes.NewReader(compressed.Bytes())),
	}, 4)
	require.ErrorIs(t, err, codec.ErrDecompressedBodyTooLarge)
	require.Equal(t, "gzip", headers.Get("Content-Encoding"))
	require.Equal(t, "9", headers.Get("Content-Length"))

	_, err = ReadDecodedUpstreamBody(&http.Response{
		Header: http.Header{"Content-Encoding": {"gzip"}},
		Body:   io.NopCloser(bytes.NewReader([]byte("not-gzip"))),
	}, 64)
	require.Error(t, err)
	require.NotErrorIs(t, err, codec.ErrDecompressedBodyTooLarge)
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }
