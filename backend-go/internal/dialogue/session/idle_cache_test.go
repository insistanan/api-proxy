package session

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

func cachedSession(m *SessionManager, id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.sessions[id]
	return ok
}

func ageCachedSession(m *SessionManager, id string, age time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sessions[id].LastAccessAt = time.Now().Add(-age)
}

// 空闲会话只退出内存缓存，SQLite 历史保留，可按 response ID 重新加载。
func TestCleanupEvictsIdleCachedSessionButKeepsHistory(t *testing.T) {
	m, _, db, _ := newTurnFixture(t)
	ctx := context.Background()
	turn, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "idle"}}, 0, false, "idle-response", "owner", false))
	turn.Close()
	id := turn.Snapshot.ID
	require.True(t, cachedSession(m, id))
	ageCachedSession(m, id, m.cacheIdleTTL+time.Minute)

	m.cleanup()

	require.False(t, cachedSession(m, id))
	require.Equal(t, 1, sessionRowCount(t, db))
	history, err := m.BeginTurn(ctx, "idle-response", "")
	require.NoError(t, err)
	defer history.Close()
	require.Len(t, history.Snapshot.Messages, 1)
	require.Equal(t, "idle", history.Snapshot.Messages[0].Content)
}

func TestCleanupKeepsIdleCachedSessionWithActiveTurn(t *testing.T) {
	m, _, _, _ := newTurnFixture(t)
	ctx := context.Background()
	first, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	require.NoError(t, first.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "busy"}}, 0, false, "busy-response", "owner", false))
	first.Close()
	inflight, err := m.BeginTurn(ctx, "busy-response", "")
	require.NoError(t, err)
	defer inflight.Close()
	id := inflight.Snapshot.ID
	ageCachedSession(m, id, m.cacheIdleTTL+time.Minute)

	m.cleanup()

	require.True(t, cachedSession(m, id))
}

func TestCleanupKeepsRecentlyUsedCachedSession(t *testing.T) {
	m, _, _, _ := newTurnFixture(t)
	ctx := context.Background()
	turn, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "fresh"}}, 0, false, "fresh-response", "owner", false))
	turn.Close()
	require.Greater(t, m.cacheIdleTTL, time.Minute)
	ageCachedSession(m, turn.Snapshot.ID, m.cacheIdleTTL-time.Minute)

	m.cleanup()

	require.True(t, cachedSession(m, turn.Snapshot.ID))
}
