package logger

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 池中复用的 writer 必须产出与每次新建 writer 完全一致的压缩字节。
func TestEncodeStoredBody_PooledWriterMatchesFreshWriter(t *testing.T) {
	body := []byte(strings.Repeat(`{"text":"日志正文 abc"}`, 2000))
	require.GreaterOrEqual(t, len(body), minCompressedBodyBytes)
	want := compressWithFreshWriter(t, body)
	for range 8 {
		got, encoding, err := encodeStoredBody(body)
		require.NoError(t, err)
		require.Equal(t, bodyEncodingGzip, encoding)
		require.Equal(t, want, got)
	}
}

func compressWithFreshWriter(t *testing.T, body []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Grow(len(body) / 2)
	writer := gzip.NewWriter(&buf)
	_, err := writer.Write(body)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return buf.Bytes()
}
