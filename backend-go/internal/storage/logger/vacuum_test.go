package logger

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

	// 运行日志不压缩、不去重，确保清理前数据库确实占用多页。
	_, err = store.db.Exec(`INSERT INTO app_logs(unix_milli, timestamp, message) VALUES (?, '', ?)`, time.Now().UnixMilli(), strings.Repeat("app log ", 1<<18))
	require.NoError(t, err)
	_, err = store.Purge(context.Background(), PurgeOptions{All: true})
	require.NoError(t, err)
	after, err := store.GetStorageStatus(context.Background())
	require.NoError(t, err)
	require.Zero(t, after.FreeBytes)
	require.Less(t, after.DatabaseBytes, int64(1<<20))
}

// 增量库删除数据后空闲页不会自动归还，需要显式回收。
func TestReclaimFreePagesShrinksIncrementalDatabase(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })

	_, err = store.db.Exec(`INSERT INTO app_logs(unix_milli, timestamp, message) VALUES (?, '', ?)`, time.Now().UnixMilli(), strings.Repeat("app log ", 1<<18))
	require.NoError(t, err)
	_, err = store.db.Exec(`DELETE FROM app_logs`)
	require.NoError(t, err)
	var before, after int
	require.NoError(t, store.db.QueryRow(`PRAGMA freelist_count`).Scan(&before))
	require.Greater(t, before, 16)

	require.NoError(t, store.reclaimFreePages(16))
	require.NoError(t, store.db.QueryRow(`PRAGMA freelist_count`).Scan(&after))
	// 启动时的后台清理轮次也会回收，所以只断言至少回收了本次请求的页数。
	require.LessOrEqual(t, after, before-16)
}
