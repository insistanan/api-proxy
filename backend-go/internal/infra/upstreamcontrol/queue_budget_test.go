package upstreamcontrol

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestQueueBudget_WaitsThirtySecondsAndCanAcquireAfterTen(t *testing.T) {
	for _, releaseAfterTen := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			controller := NewController()
			id := NewIdentity("https://example.com", "responses", "fixture")
			controller.Reconcile(map[Identity]int{id: 1})
			lease, _, err := controller.Acquire(context.Background(), id)
			require.NoError(t, err)
			defer lease.Release()
			queued := asyncAcquire(context.Background(), controller, id)
			synctest.Wait()
			time.Sleep(11 * time.Second)
			synctest.Wait()
			select {
			case result := <-queued:
				t.Fatalf("未到 30 秒就退出队列: %v", result.err)
			default:
			}
			if releaseAfterTen {
				lease.Release()
				result := <-queued
				require.NoError(t, result.err)
				result.lease.Release()
				return
			}
			time.Sleep(18 * time.Second)
			synctest.Wait()
			select {
			case result := <-queued:
				t.Fatalf("第 29 秒提前退出队列: %v", result.err)
			default:
			}
			time.Sleep(time.Second)
			synctest.Wait()
			require.ErrorIs(t, (<-queued).err, ErrQueueTimeout)
		})
	}
}
