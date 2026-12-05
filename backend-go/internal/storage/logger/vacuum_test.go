package logger

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 新库在首次建表前启用增量回收；旧库保持原模式，避免隐含的整体 VACUUM。
func TestAutoVacuumModeSelection(t *testing.T) {
	fresh, err := Open(filepath.Join(t.TempDir(), "fresh.db"))
	require.NoError(t, err)
	require.Equal(t, autoVacuumIncremental, fresh.autoVacuum)
	require.NoError(t, fresh.Close())

	legacyPath := filepath.Join(t.TempDir(), "legacy.db")
	// 模拟已有库：先独立建一张表，Open 时不再处于“空库”状态。
	raw, err := sql.Open("sqlite", legacyPath)
	require.NoError(t, err)
	_, err = raw.Exec(`CREATE TABLE existing (id INTEGER PRIMARY KEY)`)
	require.NoError(t, err)
	require.NoError(t, raw.Close())

	reopened, err := Open(legacyPath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Close()) })
	require.Equal(t, 0, reopened.autoVacuum)
	require.NoError(t, reopened.reclaimFreePages(16), "非增量库不应尝试回收")
}

// 增量库里 Purge 收尾优先走增量回收，能真正缩小文件。
func TestCompactShrinksIncrementalDatabase(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	require.Equal(t, autoVacuumIncremental, store.autoVacuum)

	for i := 0; i < 40; i++ {
		require.NoError(t, store.RecordTraffic(TrafficLog{
			RequestID: "big", Phase: PhaseUpstreamResponse,
			Body: strings.Repeat("compress-me-", 20000),
		}))
	}
	require.NoError(t, store.Flush())
	_, err = store.Purge(context.Background(), PurgeOptions{All: true})
	require.NoError(t, err)
	after, err := store.GetStorageStatus(context.Background())
	require.NoError(t, err)
	// 末尾仍可能残留 1 页无法截断，其余空闲页必须已回收。
	require.LessOrEqual(t, after.FreeBytes, int64(2*4096))
	// 文件体积回到只有表结构的大小，而不是保留 40 份大正文。
	require.Less(t, after.DatabaseBytes, int64(1<<20))
}

// 增量回收库在提交时已自行截尾；非增量库不做任何回收，交由用户手动 Compact。
func TestReclaimFreePagesOnlyForIncremental(t *testing.T) {
	legacyPath := filepath.Join(t.TempDir(), "legacy.db")
	raw, err := sql.Open("sqlite", legacyPath)
	require.NoError(t, err)
	_, err = raw.Exec(`CREATE TABLE existing (id INTEGER PRIMARY KEY)`)
	require.NoError(t, err)
	require.NoError(t, raw.Close())

	store, err := Open(legacyPath)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	require.Equal(t, 0, store.autoVacuum)
	require.NoError(t, store.reclaimFreePages(cleanupVacuumPages))
	require.NoError(t, store.reclaimFreePages(-1))
}
