package upstreamreq

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/require"
)

func TestReadBufferedBodyReusesBytesAndHonorsCurrentReader(t *testing.T) {
	body := []byte("原始正文")
	req := &http.Request{Header: http.Header{"Content-Length": {"99"}}, ContentLength: 99}
	SetBufferedBody(req, body)
	for range 2 {
		got, err := ReadBufferedBody(req)
		require.NoError(t, err)
		require.Equal(t, body, got)
		require.True(t, &got[0] == &body[0], "重复尝试应复用已读入的正文")
	}
	_, err := io.CopyN(io.Discard, req.Body, 3)
	require.NoError(t, err)
	got, err := ReadBufferedBody(req)
	require.NoError(t, err)
	require.Equal(t, body[3:], got, "已消费的前缀不能被复活")
	replayed, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, got, replayed)
	require.Equal(t, int64(99), req.ContentLength)
	require.Equal(t, "99", req.Header.Get("Content-Length"))

	// 外部替换正文时不能读到之前缓存的字节。
	req.Body = io.NopCloser(strings.NewReader("新的正文"))
	got, err = ReadBufferedBody(req)
	require.NoError(t, err)
	require.Equal(t, "新的正文", string(got))
	replayed, err = io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, got, replayed)
}

func TestReadBufferedBodyReportsReadFailure(t *testing.T) {
	req := &http.Request{Body: io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))}
	_, err := ReadBufferedBody(req)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	_, err = ReadBufferedBody(nil)
	require.Error(t, err)
}
