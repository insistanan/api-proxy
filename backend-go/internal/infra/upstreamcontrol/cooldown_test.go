package upstreamcontrol

import (
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIgnore429_SharedAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := NewController()
		id := NewIdentity("https://example.com", "openai", "test")
		c.Reconcile(map[Identity]int{id: 1})
		lease, _, err := c.Acquire(t.Context(), id)
		require.NoError(t, err)
		lease.RecordRateLimit("600", time.Now(), false)
		lease.Release()
		before, ok := c.State(id)
		require.True(t, ok)
		require.NotEmpty(t, before.CooldownID)

		scope := WithScope(t.Context())
		candidate := Candidate{Controller: c, Identity: id}
		_, _, _, err = AcquireRequest(WithCandidate(scope, candidate))
		require.ErrorIs(t, err, ErrCooldown)
		candidate.Ignore429 = true
		ctx := WithCandidate(scope, candidate)
		lease, _, _, err = AcquireRequest(ctx)
		require.NoError(t, err)
		lease.RecordRateLimit("1200", time.Now(), true)
		lease.RecordResponse(http.StatusOK, nil)
		_, _, _, err = AcquireRequest(WithBackgroundAdmission(ctx))
		require.ErrorIs(t, err, ErrBackgroundBusy)
		lease.Release()

		after, ok := c.State(id)
		require.True(t, ok)
		require.Equal(t, before, after)
		require.Equal(t, 1, c.RetryCooldown(scope, id, false).Streak)
		require.False(t, c.RetryCooldown(scope, id, true).ExceedsBudget)
		require.True(t, c.SkipCooldown(before.CooldownID))
	})
}

func BenchmarkAcquireRequest_Ignore429(b *testing.B) {
	c := NewController()
	id := NewIdentity("https://example.com", "openai", "test")
	c.Reconcile(map[Identity]int{id: 1})
	ctx := WithCandidate(WithScope(b.Context()), Candidate{Controller: c, Identity: id, Ignore429: true})
	b.ReportAllocs()
	for b.Loop() {
		lease, _, _, err := AcquireRequest(ctx)
		if err != nil {
			b.Fatal(err)
		}
		lease.RecordResponse(http.StatusTooManyRequests, nil)
		lease.Release()
	}
}
