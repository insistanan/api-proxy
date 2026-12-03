package clients_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/plugins"
)

func TestPluginTasks_CancelAndCloseWaitForRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := clients.NewPluginManager(plugins.New(nil))
		started, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var releaseOnce sync.Once
		releaseTask := func() { releaseOnce.Do(func() { close(release) }) }
		t.Cleanup(func() { releaseTask(); require.NoError(t, manager.Close()) })
		task, err := manager.Start("dsh", "profile", "update", true, func(ctx context.Context) (plugins.Outcome, error) {
			close(started)
			<-ctx.Done()
			close(cancelled)
			<-release
			return plugins.Outcome{Committed: true, Application: "restored", NativeRequestID: "native-request"}, ctx.Err()
		})
		require.NoError(t, err)
		<-started
		require.NotEmpty(t, task.ID)
		require.Equal(t, "running", task.State)
		_, err = manager.Start("dsh", "other-profile", "install", false, nil)
		require.ErrorIs(t, err, clients.ErrPluginTaskRunning)
		require.ErrorIs(t, manager.Cancel("missing"), clients.ErrPluginTaskNotFound)
		require.NoError(t, manager.Cancel(task.ID))
		<-cancelled
		closed := make(chan error, 1)
		go func() { closed <- manager.Close() }()
		synctest.Wait()
		select {
		case <-closed:
			t.Fatal("恢复结果返回前管理器已退出")
		default:
		}
		releaseTask()
		require.NoError(t, <-closed)
		result := manager.Tasks("dsh")
		require.Len(t, result, 1)
		require.Equal(t, task.ID, result[0].ID)
		require.Equal(t, "cancelled", result[0].State)
		require.True(t, result[0].Committed)
		require.Equal(t, "restored", result[0].Application)
		require.Equal(t, "native-request", result[0].NativeRequestID)
		require.NotEmpty(t, result[0].Error)
		require.Empty(t, manager.Tasks("claude"))
		_, err = manager.Start("claude", "", "install", false, nil)
		require.ErrorIs(t, err, clients.ErrPluginManagerClosed)
	})
}

func TestPluginTasks_CloseCancelsActiveWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		manager := clients.NewPluginManager(plugins.New(nil))
		defer func() { require.NoError(t, manager.Close()) }()
		_, err := manager.Start("claude", "", "install", false, func(ctx context.Context) (plugins.Outcome, error) {
			<-ctx.Done()
			return plugins.Outcome{}, ctx.Err()
		})
		require.NoError(t, err)
		require.NoError(t, manager.Close())
		result := manager.Tasks("claude")
		require.Len(t, result, 1)
		require.Equal(t, "cancelled", result[0].State)
	})
}

func TestPluginTasks_PreserveOutcomeAndFailure(t *testing.T) {
	for _, test := range []struct {
		name  string
		state string
		run   func(context.Context) (plugins.Outcome, error)
	}{
		{"成功", "complete", func(context.Context) (plugins.Outcome, error) {
			return plugins.Outcome{Message: "已完成", Committed: true}, nil
		}},
		{"部分提交失败", "failed", func(context.Context) (plugins.Outcome, error) {
			return plugins.Outcome{Message: "需核对", Committed: true}, errors.New("更新失败")
		}},
		{"任务异常", "failed", func(context.Context) (plugins.Outcome, error) {
			panic("任务异常")
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				manager := clients.NewPluginManager(plugins.New(nil))
				defer func() { require.NoError(t, manager.Close()) }()
				task, err := manager.Start("claude", "", "install", false, test.run)
				require.NoError(t, err)
				synctest.Wait()
				result := manager.Tasks("claude")
				require.Len(t, result, 1)
				require.Equal(t, task.ID, result[0].ID)
				require.Equal(t, test.state, result[0].State)
				require.True(t, result[0].Committed)
				if test.state == "failed" {
					require.NotEmpty(t, result[0].Error)
				} else {
					require.Equal(t, "已完成", result[0].Message)
					require.Empty(t, result[0].Error)
				}
			})
		})
	}
}
