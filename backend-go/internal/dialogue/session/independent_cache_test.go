package session

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

// 3A：无 previous_response_id 的独立轮次提交后不常驻内存缓存，
// 但历史仍落盘，可按 response ID 冷加载恢复。
func TestIndependentTurnDoesNotStayInMemoryCache(t *testing.T) {
	m, _, db, id := newTurnFixture(t)
	// 预算足够大，排除“因预算不足才不缓存”的可能。
	m.SetHistoryBudgetProvider(func() int { return 64 << 20 })
	ctx := context.Background()

	turn, err := m.BeginIndependentTurn(ctx, id)
	require.NoError(t, err)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{
		{Type: "message", Content: "第一轮完整历史"},
	}, 0, false, "ind-1", "owner", false))
	require.False(t, cachedSession(m, turn.Snapshot.ID), "独立轮次提交后不应占用内存缓存")
	require.Zero(t, m.CacheStatus().HistoryBytes, "独立轮次历史不占缓存预算")
	turn.Close()

	var count int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM response_session_items WHERE session_id=?`, turn.Snapshot.ID).Scan(&count))
	require.Equal(t, 1, count, "历史仍要落盘")

	restored, err := m.BeginTurn(ctx, "ind-1", id)
	require.NoError(t, err)
	defer restored.Close()
	require.Len(t, restored.Snapshot.Messages, 1)
	require.Equal(t, "第一轮完整历史", restored.Snapshot.Messages[0].Content)
}

// 续轮（带 previous_response_id）仍按预算缓存，避免每次续轮都回读 SQLite。
func TestContinuedTurnStaysInMemoryCache(t *testing.T) {
	m, _, _, id := newTurnFixture(t)
	m.SetHistoryBudgetProvider(func() int { return 64 << 20 })
	ctx := context.Background()

	first, err := m.BeginIndependentTurn(ctx, id)
	require.NoError(t, err)
	require.NoError(t, first.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "根"}}, 0, false, "root", "owner", false))
	first.Close()

	continued, err := m.BeginTurn(ctx, "root", id)
	require.NoError(t, err)
	require.NoError(t, continued.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "续"}}, 0, false, "next", "owner", false))
	require.True(t, cachedSession(m, continued.Snapshot.ID), "续轮历史应留在缓存")
	continued.Close()

	status := m.CacheStatus()
	require.Positive(t, status.HistoryBytes)
	require.Equal(t, 1, status.Sessions)
}

// 缓存淘汰后，独立轮次历史仍可由 response ID 恢复，不依赖内存副本。
func TestEvictedIndependentHistoryReloadsFromDisk(t *testing.T) {
	m, _, _, id := newTurnFixture(t)
	ctx := context.Background()

	turn, err := m.BeginIndependentTurn(ctx, id)
	require.NoError(t, err)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "磁盘副本"}}, 0, false, "disk", "owner", false))
	turn.Close()

	m.mu.Lock()
	m.evictIdleCacheLocked(time.Now().Add(2 * time.Hour))
	m.mu.Unlock()

	reloaded, err := m.BeginTurn(ctx, "disk", id)
	require.NoError(t, err)
	defer reloaded.Close()
	require.Len(t, reloaded.Snapshot.Messages, 1)
	require.Equal(t, "磁盘副本", reloaded.Snapshot.Messages[0].Content)
}
