package session

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

func sessionRowCount(t *testing.T, db *sql.DB) int {
	t.Helper()
	var count int
	require.NoError(t, db.QueryRow(`SELECT COUNT(*) FROM response_sessions`).Scan(&count))
	return count
}

func commitOneTurn(t *testing.T, m *SessionManager, responseID string) string {
	t.Helper()
	ctx := context.Background()
	turn, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	defer turn.Close()
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: responseID}}, 0, false, responseID, "owner", false))
	return responseID
}

// 上游失败等原因没有提交的请求会留下空会话行；容量淘汰必须先清掉它们，不能挤掉真实历史。
func TestCapacityEvictionDropsEmptySessionsBeforeCommittedHistory(t *testing.T) {
	m, _, db, _ := newTurnFixture(t)
	ctx := context.Background()
	m.SetMaxSessions(2)
	commitOneTurn(t, m, "kept")
	abandoned, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	abandoned.Close()
	next, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	defer next.Close()
	require.Equal(t, 2, sessionRowCount(t, db))
	history, err := m.BeginTurn(ctx, "kept", "")
	require.NoError(t, err)
	defer history.Close()
	require.Len(t, history.Snapshot.Messages, 1)
	_, err = m.GetSession(abandoned.Snapshot.ID)
	require.Error(t, err)
}

func TestCleanupRemovesAbandonedEmptySessionsOnly(t *testing.T) {
	m, _, db, _ := newTurnFixture(t)
	ctx := context.Background()
	commitOneTurn(t, m, "kept")
	abandoned, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	abandoned.Close()
	inflight, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	defer inflight.Close()
	require.Equal(t, 3, sessionRowCount(t, db))

	m.cleanup()

	require.Equal(t, 2, sessionRowCount(t, db))
	_, err = m.GetSession(abandoned.Snapshot.ID)
	require.Error(t, err)
	_, err = m.GetSession(inflight.Snapshot.ID)
	require.NoError(t, err)
	require.NoError(t, inflight.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "late"}}, 0, false, "inflight-response", "owner", false))
	history, err := m.BeginTurn(ctx, "kept", "")
	require.NoError(t, err)
	history.Close()
}

func TestMemoryCleanupRemovesAbandonedEmptySessions(t *testing.T) {
	m := newSessionManager(0, 0, 0, nil)
	ctx := context.Background()
	turn, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "kept"}}, 0, false, "kept", "owner", false))
	turn.Close()
	abandoned, err := m.BeginTurn(ctx, "", "")
	require.NoError(t, err)
	abandoned.Close()

	m.cleanup()

	_, err = m.GetSession(abandoned.Snapshot.ID)
	require.Error(t, err)
	_, err = m.GetSession(turn.Snapshot.ID)
	require.NoError(t, err)
}

// 迁移前的旧行 version 也是 0，但带有正文，清理不能把它当成空会话。
func TestCleanupKeepsLegacyRowWithHistoryAtVersionZero(t *testing.T) {
	m, _, db, _ := newTurnFixture(t)
	_, err := db.Exec(`INSERT INTO response_sessions(id,conversation_id,messages_json,last_response_id,created_at,last_access_at,version) VALUES ('legacy','','[{"type":"message","content":"old"}]','',1,?,0)`, time.Now().Unix())
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO response_sessions(id,conversation_id,messages_json,last_response_id,created_at,last_access_at,version) VALUES ('legacy-mapped','','[]','r',1,?,0)`, time.Now().Unix())
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO response_session_mappings(response_id,session_id,upstream_identity,alias_key,boundary_json) VALUES ('r','legacy-mapped','','','{}')`)
	require.NoError(t, err)

	m.cleanup()

	require.Equal(t, 2, sessionRowCount(t, db))
}
