package logbody

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBufferBoundsCollectionAndTracksOriginalSize(t *testing.T) {
	for _, limit := range []int{0, 128} {
		buffer := Buffer{Limit: limit}
		chunk := strings.Repeat("x", 1024)
		for range 1000 {
			n, err := buffer.WriteString(chunk)
			require.NoError(t, err)
			require.Equal(t, len(chunk), n)
		}
		require.Equal(t, limit, buffer.Len())
		require.Equal(t, 1024000, buffer.OriginalBytes)
		require.True(t, buffer.Truncated)
	}
}

func TestBuffer_MixedWritesOwnCapturedBytesAndKeepCountingAfterLimit(t *testing.T) {
	for _, limit := range []int{0, 3, 5, 16} {
		buffer := Buffer{Limit: limit}
		_, err := buffer.WriteString("ab")
		require.NoError(t, err)
		chunk := []byte("cdef")
		n, err := buffer.Write(chunk)
		require.NoError(t, err)
		require.Equal(t, 4, n)
		clear(chunk)
		n, err = buffer.Write([]byte("gh"))
		require.NoError(t, err)
		require.Equal(t, 2, n)
		require.Equal(t, "abcdefgh"[:min(limit, 8)], buffer.String())
		require.Equal(t, 8, buffer.OriginalBytes)
		require.Equal(t, limit < 8, buffer.Truncated)
	}
}
