package conversation

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func TestMarkState_FlushBeforeQueryAndStop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "conversations.db")
	r, err := NewPersistentRegistry(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, r.Stop()) })
	ctx := t.Context()
	rec, err := r.ObserveRequestWithError(ctx, Observation{APIKind: "chat", ConversationID: "demo"})
	require.NoError(t, err)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() { r.MarkFailure(rec.ID, "chat", "rejected") })
	}
	wg.Wait()
	page, err := r.QueryPage(ctx, ListOptions{Page: 1, PageSize: 10, Query: "rejected"})
	require.NoError(t, err)
	require.Len(t, page.Conversations, 1)
	require.EqualValues(t, 16, page.Conversations[0].ErrorCount)
	_, err = r.SetName(ctx, rec.ID, "new name")
	require.NoError(t, err)
	r.MarkSuccess(rec.ID, DeliveryTarget{Kind: "chat", Model: "final"})
	r.MarkComplete(rec.ID, "chat")
	require.NoError(t, r.Stop())
	reopened, err := NewPersistentRegistry(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reopened.Stop()) })
	stored, err := reopened.Lookup(ctx, rec.ID)
	require.NoError(t, err)
	require.NotNil(t, stored)
	require.Equal(t, "new name", stored.Name)
	require.Equal(t, "final", stored.LastDelivered.Model)
	require.Empty(t, stored.LastError)
	require.EqualValues(t, 16, stored.ErrorCount)
}

type stateTestDeletion struct{}

func (stateTestDeletion) DeleteWithRecords(ctx context.Context, _ string, db *sql.DB, deleteRecords func(*sql.Tx) error) error {
	return sqlitedb.WithWriteTx(ctx, db, "Conversation", deleteRecords)
}

func TestMarkState_DeleteDoesNotRecreate(t *testing.T) {
	r, err := NewPersistentRegistry(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, r.Stop()) })
	rec, err := r.ObserveRequestWithError(t.Context(), Observation{APIKind: "chat"})
	require.NoError(t, err)
	r.MarkFailure(rec.ID, "chat", "error")
	require.NoError(t, r.DeleteWithHistory(t.Context(), rec.ID, stateTestDeletion{}))
	r.MarkComplete(rec.ID, "chat")
	require.NoError(t, r.flushStates(t.Context()))
	stored, err := r.Lookup(t.Context(), rec.ID)
	require.NoError(t, err)
	require.Nil(t, stored)
}

func TestMarkState_RecoverAfterFailedBatch(t *testing.T) {
	r, err := NewPersistentRegistry(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, r.Stop()) })
	ctx := t.Context()
	rec, err := r.ObserveRequestWithError(ctx, Observation{APIKind: "chat"})
	require.NoError(t, err)
	_, err = r.store.db.Exec(`CREATE TRIGGER reject_state BEFORE UPDATE ON conversations BEGIN SELECT RAISE(ABORT, 'reject state'); END`)
	require.NoError(t, err)
	r.MarkFailure(rec.ID, "chat", "first")
	r.MarkComplete(rec.ID, "chat")
	_, err = r.QueryPage(ctx, ListOptions{Page: 1, PageSize: 10})
	require.ErrorContains(t, err, "reject state")
	_, err = r.store.db.Exec(`DROP TRIGGER reject_state`)
	require.NoError(t, err)
	r.MarkFailure(rec.ID, "chat", "second")
	page, err := r.QueryPage(ctx, ListOptions{Page: 1, PageSize: 10, Query: "second"})
	require.NoError(t, err)
	require.Len(t, page.Conversations, 1)
	cached, err := r.Lookup(ctx, rec.ID)
	require.NoError(t, err)
	require.EqualValues(t, 2, cached.ErrorCount)
	require.False(t, cached.stateDirty)
	require.Empty(t, cached.PersistenceError)
}

func TestMarkState_WriteErrorRetainsSnapshot(t *testing.T) {
	r, err := NewPersistentRegistry(":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { require.ErrorContains(t, r.Stop(), "reject state") })
	rec, err := r.ObserveRequestWithError(t.Context(), Observation{APIKind: "chat"})
	require.NoError(t, err)
	_, err = r.store.db.Exec(`CREATE TRIGGER reject_state BEFORE UPDATE ON conversations BEGIN SELECT RAISE(ABORT, 'reject state'); END`)
	require.NoError(t, err)
	r.MarkFailure(rec.ID, "chat", "error")
	require.ErrorContains(t, r.flushStates(t.Context()), "reject state")
	cached, err := r.Lookup(t.Context(), rec.ID)
	require.NoError(t, err)
	require.True(t, cached.stateDirty)
	require.NotEmpty(t, cached.PersistenceError)
	_, err = r.SetName(t.Context(), rec.ID, "failed name")
	require.ErrorContains(t, err, "reject state")
	cached, err = r.Lookup(t.Context(), rec.ID)
	require.NoError(t, err)
	require.Empty(t, cached.Name)
	require.True(t, cached.stateDirty)
}
