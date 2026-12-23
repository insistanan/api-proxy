package logger

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestRecordRuntimeLog_PreservesMetadataAndLongMessages(t *testing.T) {
	store, err := Open(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	at := time.Now().UTC()
	long := strings.Repeat("文", maxAppLineBytes/3+1)
	require.NoError(t, store.RecordRuntimeLog(at, "HTTP-访问", "请求结束"))
	require.NoError(t, store.RecordRuntimeLog(at, "HTTP-访问", long))
	require.NoError(t, store.Flush())
	rows, err := store.QueryAppLogs(t.Context(), QueryOptions{From: at.UnixMilli(), To: at.UnixMilli()})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.Equal(t, at.Format(time.RFC3339Nano), rows[0].Timestamp)
	for _, row := range rows {
		require.Equal(t, "HTTP-访问", row.Tag)
		require.Equal(t, at.UnixMilli(), row.UnixMilli)
	}
	require.Equal(t, "请求结束", rows[0].Message)
	require.True(t, utf8.ValidString(rows[1].Message))
	require.True(t, utf8.ValidString(rows[2].Message))
	require.Equal(t, long, rows[1].Message+rows[2].Message)
}
