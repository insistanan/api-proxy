package upstreamcontrol

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCooldown_IsolatedWavesAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		a := NewIdentity("https://example.test", "responses", "a")
		b := NewIdentity("https://example.test", "responses", "b")
		c.Reconcile(map[Identity]int{a: 3, b: 1})
		ctx := WithScope(t.Context())
		acquire := func(id Identity) *Lease {
			t.Helper()
			lease, _, _, err := AcquireRequest(WithCandidate(ctx, c, id, false, ""))
			require.NoError(t, err)
			return lease
		}
		window := func(id Identity) Cooldown {
			return c.RetryCooldown(ctx, id)
		}
		for range 5 {
			acquire(b).Release()
		}
		first, concurrent := acquire(a), acquire(a)
		first.RecordResponse(429, nil)
		first.Release()
		initial := window(a)
		require.Equal(t, 1, initial.Streak)
		require.Equal(t, "backoff", initial.Source)
		require.GreaterOrEqual(t, time.Until(initial.Until), time.Second)
		require.LessOrEqual(t, time.Until(initial.Until), 1500*time.Millisecond)
		concurrent.RecordResponse(429, nil)
		concurrent.Release()
		require.Equal(t, initial, window(a))
		require.Zero(t, window(b))

		queued := asyncAcquire(ctx, c, a)
		synctest.Wait()
		time.Sleep(time.Until(initial.Until))
		second := <-queued
		require.NoError(t, second.err)
		late := acquire(a)
		second.lease.RecordResponse(429, http.Header{"Retry-After": {"invalid"}})
		second.lease.Release()
		late.RecordResponse(200, nil)
		late.Release()
		require.Equal(t, 2, window(a).Streak)
		require.GreaterOrEqual(t, time.Until(window(a).Until), 2*time.Second)
		require.LessOrEqual(t, time.Until(window(a).Until), 3*time.Second)
		time.Sleep(time.Until(window(a).Until))
		success := acquire(a)
		success.RecordResponse(200, nil)
		success.Release()
		require.Zero(t, window(a).Streak)
		for i := 1; i <= 7; i++ {
			lease := acquire(a)
			lease.RecordResponse(429, nil)
			lease.Release()
			delay := time.Until(window(a).Until)
			base := time.Second << min(i-1, 5)
			require.GreaterOrEqual(t, delay, base)
			require.LessOrEqual(t, delay, base+base/2)
			time.Sleep(delay)
		}
		time.Sleep(rateLimitResetAfter)
		lease := acquire(a)
		lease.RecordResponse(429, nil)
		lease.Release()
		require.Equal(t, 1, window(a).Streak)
	})
}

func TestCooldown_ExplicitDeadlineAndQueueBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.test", "gemini", "a")
		c.Reconcile(map[Identity]int{id: 2})
		one, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		defer one.Release()
		two, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		defer two.Release()
		one.RecordResponse(429, http.Header{"Retry-After": {"5"}})
		short, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		require.True(t, c.RetryCooldown(short, id).ExceedsBudget)
		require.False(t, c.RetryCooldown(t.Context(), id).ExceedsBudget)
		two.RecordResponse(429, http.Header{"Retry-After": {"120"}})
		window := c.RetryCooldown(t.Context(), id)
		require.Equal(t, 1, window.Streak)
		require.Equal(t, "retry_after_scaled", window.Source)
		require.Equal(t, 12*time.Second, time.Until(window.Until))
		require.True(t, window.ExceedsBudget, "仍按上游原始等待判断是否值得自动重试")

		ctx := WithCandidate(WithScope(short), c, id, false, "")
		_, _, _, err = AcquireRequest(ctx)
		require.ErrorIs(t, err, ErrCooldown)
		_, _, _, err = AcquireRequest(ctx)
		require.ErrorIs(t, err, ErrSkipped)
		require.ErrorIs(t, err, ErrCooldown)
	})
}

func TestSkipCooldown_WakesQueueAndPreservesNextLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.test", "gemini", "first")
		other := NewIdentity("https://example.test", "gemini", "second")
		c.Reconcile(map[Identity]int{id: 1, other: 1})
		first, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		first.RecordResponse(429, http.Header{"Retry-After": {"120"}})
		first.Release()
		second, _, err := c.Acquire(t.Context(), other)
		require.NoError(t, err)
		second.RecordResponse(429, http.Header{"Retry-After": {"7"}})
		second.Release()

		queued := asyncAcquire(t.Context(), c, id)
		synctest.Wait()
		before, ok := c.State(id)
		require.True(t, ok)
		require.Equal(t, 1, before.Queued)
		require.NotEmpty(t, before.CooldownID)
		require.False(t, c.SkipCooldown(""))
		require.True(t, c.SkipCooldown(before.CooldownID))
		resumed := receiveAcquire(t, queued)
		require.NoError(t, resumed.err)
		defer resumed.lease.Release()
		require.True(t, c.RetryCooldown(t.Context(), id).Until.IsZero())
		require.Equal(t, 700*time.Millisecond, time.Until(c.RetryCooldown(t.Context(), other).Until))

		resumed.lease.RecordResponse(429, http.Header{"Retry-After": {"120"}})
		next, ok := c.State(id)
		require.True(t, ok)
		require.NotEmpty(t, next.CooldownID)
		require.NotEqual(t, before.CooldownID, next.CooldownID)
		require.False(t, c.SkipCooldown(before.CooldownID))
		require.Equal(t, 12*time.Second, time.Until(c.RetryCooldown(t.Context(), id).Until))
		require.True(t, c.SkipCooldown(next.CooldownID))
	})
}

func TestSkipCooldown_PreservesConcurrentModelCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.test", "gemini", "key")
		c.Reconcile(map[Identity]int{id: 2})
		limited, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		full, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		limited.RecordResponse(429, http.Header{"Retry-After": {"600"}})
		limited.Release()
		full.RecordRateLimit("45", time.Now(), true)
		full.Release()
		before, ok := c.State(id)
		require.True(t, ok)
		require.True(t, c.SkipCooldown(before.CooldownID))
		after, ok := c.State(id)
		require.True(t, ok)
		require.Empty(t, after.CooldownID)
		require.Equal(t, time.Now().Add(45*time.Second).UnixMilli(), after.CooldownUntil)
	})
}

func TestCooldown_ScalesEveryRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.test", "gemini", "key")
		c.Reconcile(map[Identity]int{id: 1})
		for _, tc := range []struct {
			header string
			wait   time.Duration
		}{
			{"120", 12 * time.Second},
			{"120", 12 * time.Second},
			{"600", time.Minute},
			{"60", 6 * time.Second},
			{"15", 1500 * time.Millisecond},
			{"0", 0},
		} {
			lease, _, err := c.Acquire(t.Context(), id)
			require.NoError(t, err)
			lease.RecordResponse(429, http.Header{"Retry-After": {tc.header}})
			lease.Release()
			require.Equal(t, tc.wait, time.Until(c.RetryCooldown(t.Context(), id).Until))
			time.Sleep(tc.wait)
		}
	})
}

func TestCooldown_ConcurrentResponsesKeepLongestDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.test", "responses", "key")
		c.Reconcile(map[Identity]int{id: 2})
		first, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		late, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		first.RecordResponse(429, http.Header{"Retry-After": {"50"}})
		first.Release()
		before, _ := c.State(id)
		time.Sleep(2 * time.Second)
		late.RecordResponse(429, http.Header{"Retry-After": {time.Now().Add(2 * time.Minute).UTC().Format(http.TimeFormat)}})
		late.Release()
		require.False(t, c.SkipCooldown(before.CooldownID))
		require.Equal(t, 12*time.Second, time.Until(c.RetryCooldown(t.Context(), id).Until))
		updated, _ := c.State(id)
		time.Sleep(12 * time.Second)
		require.False(t, c.SkipCooldown(updated.CooldownID))
		require.False(t, c.RetryCooldown(t.Context(), id).ExceedsBudget)
	})
}

func TestCooldown_CancelWhileQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.test", "responses", "a")
		c.Reconcile(map[Identity]int{id: 1})
		lease, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		lease.RecordResponse(429, http.Header{"Retry-After": {"15"}})
		lease.Release()
		before := c.RetryCooldown(t.Context(), id)
		ctx, cancel := context.WithCancel(t.Context())
		queued := asyncAcquire(ctx, c, id)
		synctest.Wait()
		state, ok := c.State(id)
		require.True(t, ok)
		require.Equal(t, 1, state.Queued)
		cancel()
		result := <-queued
		require.ErrorIs(t, result.err, context.Canceled)
		require.Nil(t, result.lease)
		state, ok = c.State(id)
		require.True(t, ok)
		require.Zero(t, state.Queued)
		require.Zero(t, state.Running)
		require.Equal(t, before, c.RetryCooldown(t.Context(), id))
	})
}
