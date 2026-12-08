package logger

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeltaBaseCacheDoesNotSurviveRollback(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	body := `{"input":"` + strings.Repeat("history ", 4096) + `","tag":"client"}`
	err = store.applyBatch([]queuedWrite{
		{kind: writeTraffic, traffic: normalizeTrafficLog(TrafficLog{RequestID: "rollback", Phase: PhaseClientRequest, Body: body})},
		{kind: writeKind(-1)},
	})
	require.Error(t, err)
	upstream := strings.Replace(body, `"client"`, `"upstream"`, 1)
	require.NoError(t, store.RecordTraffic(TrafficLog{RequestID: "rollback", Phase: PhaseUpstreamRequest, Body: upstream}))
	require.NoError(t, store.Flush())
	rows, err := store.QueryTrafficByRequestID(context.Background(), "rollback")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, upstream, rows[0].Body, "回滚后不能生成依赖不存在基准的差分")
}
