package logger

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func openFailingLogStore(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() {
		if !store.closed {
			require.NoError(t, store.Close())
		}
	})
	_, err = store.db.Exec(`CREATE TRIGGER reject_log BEFORE INSERT ON app_logs
		WHEN NEW.message = 'blocked' BEGIN SELECT RAISE(ABORT, 'test write rejected'); END`)
	require.NoError(t, err)
	return store
}

func TestApplyBatch_RollsBackEarlierRowsOnFailure(t *testing.T) {
	store := openFailingLogStore(t)
	batch := []queuedWrite{
		{kind: writeApp, app: normalizeAppLog(AppLog{Message: "first"})},
		{kind: writeApp, app: normalizeAppLog(AppLog{Message: "blocked"})},
	}
	require.ErrorContains(t, store.applyBatch(batch), "test write rejected")
	page, err := store.ListRuntimeLogs(t.Context(), RuntimeLogOptions{})
	require.NoError(t, err)
	require.Empty(t, page.Logs, "事务失败不能留下批次中的第一条记录")
}

func TestFlush_RetainsAcceptedLogUntilRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("等待日志写入循环的实际重试退避")
	}
	store := openFailingLogStore(t)
	require.NoError(t, store.RecordAppLog(AppLog{Message: "blocked"}))
	require.ErrorContains(t, store.Flush(), "test write rejected")
	require.ErrorContains(t, store.RecordAppLog(AppLog{Message: "rejected"}), "test write rejected")
	status, err := store.GetStorageStatus(t.Context())
	require.NoError(t, err)
	require.Contains(t, status.WriteError, "test write rejected")
	require.Positive(t, status.Queue.WriteFailures)
	require.Equal(t, 1, status.Queue.PendingEntries)
	require.Equal(t, uint64(1), status.Queue.AcceptedWrites)
	require.Equal(t, uint64(1), status.Queue.RejectedWrites)

	_, err = store.db.Exec(`DROP TRIGGER reject_log`)
	require.NoError(t, err)
	// 故障期间 Flush 也会被拒收，等写入循环通知恢复后再提交屏障。
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	for {
		store.queueMu.Lock()
		recovered, ready := store.writeErr == nil, store.spaceReady
		store.queueMu.Unlock()
		if recovered {
			break
		}
		select {
		case <-ready:
		case <-deadline.C:
			t.Fatal("移除故障后日志写入未恢复")
		}
	}
	require.NoError(t, store.RecordAppLog(AppLog{Message: "after"}))
	require.NoError(t, store.Flush())
	page, err := store.ListRuntimeLogs(t.Context(), RuntimeLogOptions{})
	require.NoError(t, err)
	require.Len(t, page.Logs, 2)
	require.ElementsMatch(t, []string{"blocked", "after"}, []string{page.Logs[0].Message, page.Logs[1].Message})
	status, err = store.GetStorageStatus(t.Context())
	require.NoError(t, err)
	require.Empty(t, status.WriteError)
	require.Equal(t, uint64(1), status.Queue.WriteRecoveries)
	require.Zero(t, status.Queue.PendingEntries)
	require.Zero(t, status.Queue.PendingBytes)
}

func TestClose_ReportsUncommittedLogsOnPersistentFailure(t *testing.T) {
	store := openFailingLogStore(t)
	require.NoError(t, store.RecordAppLog(AppLog{Message: "blocked"}))
	require.ErrorContains(t, store.Flush(), "test write rejected")
	closeErr := store.Close()
	require.ErrorContains(t, closeErr, "未落库")
	require.ErrorContains(t, closeErr, "test write rejected")
	require.ErrorIs(t, store.Close(), closeErr)
	require.ErrorContains(t, store.Flush(), "已关闭")
	require.ErrorContains(t, store.RecordAppLog(AppLog{Message: "late"}), "已关闭")
}
