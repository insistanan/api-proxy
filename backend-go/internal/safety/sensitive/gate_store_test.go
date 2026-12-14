package sensitive

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDecidePending_RollbackAndScope(t *testing.T) {
	ctx := t.Context()
	store, err := NewGateStore(filepath.Join(t.TempDir(), "gate.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	record := func(conversation, hash string, expiry time.Time) int64 {
		item, err := store.RecordPending(ctx, GatePending{ConversationID: conversation, CommandHash: hash, ExpiresAt: expiry})
		require.NoError(t, err)
		return item.ID
	}
	future := time.Now().Add(time.Hour)
	id := record("one", "first", future)
	other := record("one", "first", future)
	expired := record("one", "first", time.Now().Add(-time.Hour))
	different := record("one", "second", future)
	outside := record("two", "first", future)

	_, err = store.db.Exec(`CREATE TRIGGER fail_decision BEFORE INSERT ON gate_decisions BEGIN SELECT RAISE(ABORT, 'decision failed'); END`)
	require.NoError(t, err)
	_, ids, err := store.DecidePending(ctx, id, GateDecisionAllow)
	require.ErrorContains(t, err, "decision failed")
	require.Empty(t, ids)
	pending, err := store.GetPending(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "waiting", pending.Status)
	_, err = store.db.Exec(`DROP TRIGGER fail_decision`)
	require.NoError(t, err)

	pending, ids, err = store.DecidePending(ctx, id, GateDecisionBlock)
	require.NoError(t, err)
	require.Equal(t, "blocked", pending.Status)
	require.Equal(t, []int64{id, other}, ids)
	for _, done := range []int64{id, other, expired} {
		_, _, err = store.DecidePending(ctx, done, GateDecisionAllow)
		require.ErrorIs(t, err, ErrGatePendingNotFound)
	}
	waiting, err := store.ListWaiting(ctx)
	require.NoError(t, err)
	require.Len(t, waiting, 2)
	require.Equal(t, different, waiting[0].ID)
	require.Equal(t, outside, waiting[1].ID)
}
