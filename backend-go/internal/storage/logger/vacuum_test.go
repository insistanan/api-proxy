package logger

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"modernc.org/sqlite"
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
	// 清理请求只负责删除，收缩由后台任务完成；这里显式压缩以验证收缩结果。
	require.NoError(t, store.Compact(context.Background()))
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

// 在真实 SQLite 连接边界注入可控延迟，既执行实际回收，也能稳定覆盖预算耗尽。
// 不启动后台循环，避免它抢先回收测试数据。
type vacuumTestConnector struct {
	path   string
	before func(context.Context, string) error
}

func (c *vacuumTestConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.Driver().Open(c.path)
	if err != nil {
		return nil, err
	}
	return &vacuumTestConn{Conn: conn, before: c.before}, nil
}

func (c *vacuumTestConnector) Driver() driver.Driver { return &sqlite.Driver{} }

type vacuumTestConn struct {
	driver.Conn
	before func(context.Context, string) error
}

func (c *vacuumTestConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.before(ctx, query); err != nil {
		return nil, err
	}
	rows, err := c.Conn.(driver.QueryerContext).QueryContext(ctx, query, args)
	if err != nil {
		return nil, err
	}
	if strings.HasPrefix(query, "PRAGMA incremental_vacuum") {
		return &vacuumTestRows{Rows: rows, ctx: ctx, query: query, before: c.before}, nil
	}
	return rows, nil
}

type vacuumTestRows struct {
	driver.Rows
	ctx    context.Context
	query  string
	before func(context.Context, string) error
}

func (r *vacuumTestRows) Next(dest []driver.Value) error {
	if err := r.before(r.ctx, "NEXT "+r.query); err != nil {
		return err
	}
	return r.Rows.Next(dest)
}

func (c *vacuumTestConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.before(ctx, query); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func newVacuumTestStore(t *testing.T, before func(context.Context, string) error) *Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "vacuum.db")
	db := sql.OpenDB(&vacuumTestConnector{path: path, before: before})
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	for _, query := range []string{
		`PRAGMA auto_vacuum=INCREMENTAL`,
		`PRAGMA journal_mode=WAL`,
		`CREATE TABLE payload (body BLOB)`,
		`INSERT INTO payload VALUES (zeroblob(8 * 1024 * 1024))`,
		`DELETE FROM payload`,
	} {
		_, err := db.Exec(query)
		require.NoError(t, err)
	}
	return &Store{db: db, readDB: db, dbPath: path, autoVacuum: autoVacuumIncremental, queue: make(chan queuedWrite, 8)}
}

func vacuumTestDelay(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestReclaimFreePages_IndependentCheckpointBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var checkpoints int
		store := newVacuumTestStore(t, func(ctx context.Context, query string) error {
			switch {
			case strings.HasPrefix(query, "PRAGMA incremental_vacuum"):
				return vacuumTestDelay(ctx, cleanupTimeout*3/4)
			case query == "PRAGMA wal_checkpoint(PASSIVE)":
				checkpoints++
				return vacuumTestDelay(ctx, cleanupTimeout/2)
			}
			return nil
		})
		var before, after int
		require.NoError(t, store.db.QueryRow(`PRAGMA freelist_count`).Scan(&before))
		require.NoError(t, store.reclaimFreePages(16))
		require.Equal(t, 1, checkpoints)
		require.NoError(t, store.db.QueryRow(`PRAGMA freelist_count`).Scan(&after))
		require.Equal(t, before-16, after)
	})
}

func TestReclaimFreePages_TimeoutShrinksNextBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts []string
		var checkpoints int
		store := newVacuumTestStore(t, func(ctx context.Context, query string) error {
			if strings.HasPrefix(query, "PRAGMA incremental_vacuum") {
				attempts = append(attempts, query)
				if len(attempts) == 1 {
					return vacuumTestDelay(ctx, 2*cleanupTimeout)
				}
			}
			if query == "PRAGMA wal_checkpoint(PASSIVE)" {
				checkpoints++
			}
			return nil
		})
		require.NoError(t, store.reclaimFreePages(cleanupVacuumPages))
		require.Zero(t, checkpoints, "回收超时后不能继续使用耗尽的预算做 checkpoint")
		require.NoError(t, store.reclaimFreePages(cleanupVacuumPages))
		require.Equal(t, []string{"PRAGMA incremental_vacuum(1024)", "PRAGMA incremental_vacuum(512)"}, attempts)
		require.Equal(t, 1, checkpoints)
	})
}

func TestReclaimFreePages_SinglePageTimeoutBacksOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		store := newVacuumTestStore(t, func(ctx context.Context, query string) error {
			if strings.HasPrefix(query, "PRAGMA incremental_vacuum") {
				attempts++
				if attempts == 1 {
					return vacuumTestDelay(ctx, 2*cleanupTimeout)
				}
			}
			return nil
		})
		require.ErrorIs(t, store.reclaimFreePages(1), context.DeadlineExceeded)
		require.NoError(t, store.reclaimFreePages(1))
		require.Equal(t, 1, attempts)
		status, err := store.GetStorageStatus(context.Background())
		require.NoError(t, err)
		require.Contains(t, status.Maintenance.CleanupError, "增量回收")
		time.Sleep(cleanupRetryInterval + time.Second)
		require.NoError(t, store.reclaimFreePages(1))
		require.Equal(t, 2, attempts)
		status, err = store.GetStorageStatus(context.Background())
		require.NoError(t, err)
		require.Empty(t, status.Maintenance.CleanupError)
	})
}

func TestReclaimFreePages_HardFailureRemainsVisible(t *testing.T) {
	sentinel := errors.New("vacuum disk error")
	attempts := 0
	store := newVacuumTestStore(t, func(_ context.Context, query string) error {
		if strings.HasPrefix(query, "PRAGMA incremental_vacuum") {
			attempts++
			return sentinel
		}
		return nil
	})
	require.ErrorIs(t, store.reclaimFreePages(16), sentinel)
	require.NoError(t, store.reclaimFreePages(16))
	require.Equal(t, 1, attempts)
	status, err := store.GetStorageStatus(context.Background())
	require.NoError(t, err)
	require.Contains(t, status.Maintenance.CleanupError, sentinel.Error())
}

func TestReclaimFreePages_YieldsToPendingWrites(t *testing.T) {
	attempts := 0
	store := newVacuumTestStore(t, func(_ context.Context, query string) error {
		if strings.HasPrefix(query, "PRAGMA incremental_vacuum") {
			attempts++
		}
		return nil
	})
	store.queueStatus.PendingEntries = cap(store.queue)/2 + 1
	require.NoError(t, store.reclaimFreePages(16))
	require.Zero(t, attempts)
	store.queueStatus.PendingEntries = 0
	require.NoError(t, store.reclaimFreePages(16))
	require.Equal(t, 1, attempts)
}

func TestReclaimFreePages_TimeoutDuringIterationShrinksBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts []string
		store := newVacuumTestStore(t, func(ctx context.Context, query string) error {
			if strings.HasPrefix(query, "PRAGMA incremental_vacuum") {
				attempts = append(attempts, query)
			}
			if strings.HasPrefix(query, "NEXT PRAGMA incremental_vacuum") && len(attempts) == 1 {
				return vacuumTestDelay(ctx, 2*cleanupTimeout)
			}
			return nil
		})
		require.NoError(t, store.reclaimFreePages(16))
		require.NoError(t, store.reclaimFreePages(16))
		require.Equal(t, []string{"PRAGMA incremental_vacuum(16)", "PRAGMA incremental_vacuum(8)"}, attempts)
	})
}

func TestCheckpointAfterCleanup_TimeoutBacksOffAndRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		store := newVacuumTestStore(t, func(ctx context.Context, query string) error {
			if query == "PRAGMA wal_checkpoint(PASSIVE)" {
				attempts++
				if attempts == 1 {
					return vacuumTestDelay(ctx, 2*cleanupTimeout)
				}
			}
			return nil
		})
		require.ErrorIs(t, store.checkpointAfterCleanup(), context.DeadlineExceeded)
		require.NoError(t, store.checkpointAfterCleanup())
		require.Equal(t, 1, attempts)
		status, err := store.GetStorageStatus(context.Background())
		require.NoError(t, err)
		require.Contains(t, status.Maintenance.CleanupError, "checkpoint")
		time.Sleep(cleanupRetryInterval + time.Second)
		require.NoError(t, store.checkpointAfterCleanup())
		require.Equal(t, 2, attempts)
		status, err = store.GetStorageStatus(context.Background())
		require.NoError(t, err)
		require.Empty(t, status.Maintenance.CleanupError)
	})
}

func TestReclaimFreePages_RejectsUnboundedBatch(t *testing.T) {
	store := newVacuumTestStore(t, func(context.Context, string) error { return nil })
	for _, pages := range []int{0, -1} {
		require.ErrorContains(t, store.reclaimFreePages(pages), "页数必须为正")
	}
}
