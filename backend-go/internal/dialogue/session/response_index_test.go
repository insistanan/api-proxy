package session

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

// 反向索引必须与正向映射逐项一致，否则删除会话会漏删或误删映射。
func requireResponseIndexConsistent(t *testing.T, m *SessionManager) {
	t.Helper()
	m.mu.RLock()
	defer m.mu.RUnlock()
	count := 0
	for sessionID, ids := range m.responseIndex {
		require.NotEmpty(t, ids, "空集合应删除: %s", sessionID)
		for responseID := range ids {
			ref, ok := m.responseMapping[responseID]
			require.True(t, ok, "索引残留: %s", responseID)
			require.Equal(t, sessionID, ref.SessionID)
			count++
		}
	}
	require.Equal(t, len(m.responseMapping), count)
}

func TestResponseIndexTracksCommitReplaceAndRemoval(t *testing.T) {
	m, _, _, _ := newTurnFixture(t)
	ctx := context.Background()
	previous := ""
	var sessionID string
	for i := 0; i < 3; i++ {
		turn, err := m.BeginTurn(ctx, previous, "")
		require.NoError(t, err)
		previous = fmt.Sprintf("r%d", i)
		require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: previous}}, 0, false, previous, "owner", false))
		sessionID = turn.Snapshot.ID
		turn.Close()
		requireResponseIndexConsistent(t, m)
	}
	other := commitOneTurn(t, m, "other")
	requireResponseIndexConsistent(t, m)

	turn, err := m.BeginTurn(ctx, previous, "")
	require.NoError(t, err)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "compaction", EncryptedContent: "x"}}, 0, false, "compacted", "owner", true))
	turn.Close()
	requireResponseIndexConsistent(t, m)
	m.mu.RLock()
	_, oldKept := m.responseMapping["r0"]
	_, otherKept := m.responseMapping[other]
	m.mu.RUnlock()
	require.False(t, oldKept)
	require.True(t, otherKept)

	m.mu.Lock()
	m.removeCachedSessionLocked(sessionID)
	m.mu.Unlock()
	requireResponseIndexConsistent(t, m)
	m.mu.RLock()
	_, otherKept = m.responseMapping[other]
	_, indexed := m.responseIndex[sessionID]
	m.mu.RUnlock()
	require.True(t, otherKept)
	require.False(t, indexed)
}

// 删除一个会话的耗时不应随其他会话的 response 总数增长。
func BenchmarkRemoveCachedSessionWithManyResponses(b *testing.B) {
	for _, total := range []int{1000, 100000} {
		b.Run(fmt.Sprint(total), func(b *testing.B) {
			m := newSessionManager(0, 0, 0, nil)
			for i := 0; i < total; i++ {
				m.setResponseMappingLocked(fmt.Sprintf("bg-%d", i), responseReference{SessionID: fmt.Sprintf("bg-sess-%d", i%128)})
			}
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m.sessions["target"] = &Session{ID: "target"}
				m.setResponseMappingLocked("target-r", responseReference{SessionID: "target"})
				m.removeCachedSessionLocked("target")
			}
		})
	}
}
