package upstreamcontrol

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAdmission_LongCooldownFailsWithoutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.com", "responses", "key")
		c.Reconcile(map[Identity]int{id: 5})
		c.CoolDown(id, time.Now().Add(31*time.Second))
		started := time.Now()
		lease, _, err := c.Acquire(context.Background(), id)
		require.Error(t, err)
		require.Nil(t, lease)
		require.Equal(t, time.Duration(0), time.Since(started), "不能进入注定超时的队列")
	})
}

func TestAdmission_CooldownUpdatesWakeQueuedRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.com", "responses", "key")
		c.Reconcile(map[Identity]int{id: 1})
		lease, _, err := c.Acquire(context.Background(), id)
		require.NoError(t, err)
		pending := asyncAcquire(context.Background(), c, id)
		synctest.Wait()
		cooldown := QueueTimeout + 5*time.Second
		c.CoolDown(id, time.Now().Add(cooldown))
		result := <-pending
		require.ErrorIs(t, result.err, ErrCooldown)
		require.True(t, IsLocalError(result.err))
		var detail *AdmissionError
		require.ErrorAs(t, result.err, &detail)
		require.Equal(t, 1, detail.State.Running)
		require.Equal(t, 1, detail.State.Limit)
		require.Positive(t, detail.State.CooldownUntil)
		lease.Release()
		state, ok := c.State(id)
		require.True(t, ok)
		require.Zero(t, state.Running)
		require.Zero(t, state.Queued)
		// 较短冷却不能把供应商要求的长冷却提前解除。
		c.CoolDown(id, time.Now().Add(time.Second))
		unchanged, _ := c.State(id)
		require.Equal(t, detail.State.CooldownUntil, unchanged.CooldownUntil)
		time.Sleep(cooldown)
		lease, _, err = c.Acquire(context.Background(), id)
		require.NoError(t, err)
		lease.Release()
	})
}

func TestAdmission_ShortCooldownStillQueuesAndRespectsContextBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.com", "responses", "key")
		c.Reconcile(map[Identity]int{id: 5})
		c.CoolDown(id, time.Now().Add(2*time.Second))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, _, err := c.Acquire(ctx, id)
		require.ErrorIs(t, err, ErrCooldown)
		pending := asyncAcquire(context.Background(), c, id)
		synctest.Wait()
		state, _ := c.State(id)
		require.Equal(t, 1, state.Queued)
		time.Sleep(2 * time.Second)
		acquired := <-pending
		require.NoError(t, acquired.err)
		acquired.lease.Release()
	})
}

func BenchmarkAdmissionUncontended(b *testing.B) {
	c := NewController()
	id := NewIdentity("https://example.com", "responses", "key")
	c.Reconcile(map[Identity]int{id: 5})
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		lease, _, err := c.Acquire(ctx, id)
		if err != nil {
			b.Fatal(err)
		}
		lease.RecordResponse(200, nil)
		lease.Release()
	}
}
