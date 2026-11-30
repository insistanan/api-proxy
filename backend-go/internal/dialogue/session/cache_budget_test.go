package session

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestCacheBudgetPreservesActiveHistoryAndRestoresEvictedHistory(t *testing.T) {
	manager, err := NewPersistentSessionManager(filepath.Join(t.TempDir(), "sessions.db"), time.Hour, 1, 0)
	require.NoError(t, err)
	defer manager.Stop()
	manager.maxLoadedBytes = 1024
	ctx := context.Background()
	turn, err := manager.BeginTurn(ctx, "", "conversation")
	require.NoError(t, err)
	t.Cleanup(turn.Close)
	body := strings.Repeat("完整历史", 1024)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Role: "user", Content: "question"}, {Type: "message", Role: "assistant", Content: body}}, 0, false, "response", "", false))
	require.Empty(t, manager.sessions)
	require.Zero(t, manager.loadedBytes, "活动租约不能让缓存绕过预算")
	require.Empty(t, manager.responseMapping)
	require.Equal(t, 1, manager.CacheStatus().ActiveTurns)
	manager.cleanup()
	restored, err := manager.BeginTurn(ctx, "response", "conversation")
	require.NoError(t, err)
	t.Cleanup(restored.Close)
	require.Len(t, restored.Snapshot.Messages, 2, "淘汰缓存后，租约仍保护超出消息上限的磁盘历史")
	require.Equal(t, body, restored.Snapshot.Messages[1].Content)
	require.Empty(t, manager.sessions)
	require.Equal(t, 2, manager.CacheStatus().ActiveTurns)
	require.Positive(t, manager.CacheStatus().ActiveSnapshotBytes, "缓存为空时仍应显示在途历史")
	require.NoError(t, restored.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "next"}}, 0, false, "response-next", "", false))
	for _, previous := range []string{"response", "response-next"} {
		history, err := manager.GetOrCreateSessionForConversation(ctx, previous, "conversation")
		require.NoError(t, err)
		require.Equal(t, body, history.Messages[1].Content)
		if previous == "response" {
			require.Len(t, history.Messages, 2)
		} else {
			require.Len(t, history.Messages, 3)
			require.Equal(t, "next", history.Messages[2].Content)
		}
	}
	turn.Close()
	restored.Close()
	require.Zero(t, manager.loadedBytes)
	require.Zero(t, manager.CacheStatus().ActiveTurns)
	require.Zero(t, manager.CacheStatus().ActiveSnapshotBytes)
	manager.cleanup()
	_, err = manager.BeginTurn(ctx, "response-next", "conversation")
	require.Error(t, err, "租约释放后仍应执行原有历史清理策略")
}

func TestCacheBudget_TracksFullHistoryAcrossHitsCommitsAndReloads(t *testing.T) {
	manager, _, _, conversationID := newTurnFixture(t)
	ctx := context.Background()
	first, err := manager.BeginTurn(ctx, "", conversationID)
	require.NoError(t, err)
	t.Cleanup(first.Close)
	require.NoError(t, first.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "first"}}, 0, false, "r1", "owner", false))
	id := first.Snapshot.ID
	initialBytes := manager.loadedBytes
	require.Equal(t, sessionCacheBytes(manager.sessions[id]), initialBytes)
	first.Close()

	for _, previous := range []string{"r1", "", "r1"} {
		history, err := manager.GetOrCreateSessionForConversation(ctx, previous, conversationID)
		require.NoError(t, err)
		require.Len(t, history.Messages, 1)
		require.Equal(t, initialBytes, manager.loadedBytes)
		require.Equal(t, initialBytes, manager.sessionBytes[id])
	}

	second, err := manager.BeginTurn(ctx, "r1", conversationID)
	require.NoError(t, err)
	t.Cleanup(second.Close)
	require.NoError(t, second.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: strings.Repeat("next", 1024)}}, 0, false, "r2", "owner", false))
	fullBytes := sessionCacheBytes(manager.sessions[id])
	require.Greater(t, fullBytes, initialBytes)
	require.Equal(t, fullBytes, manager.loadedBytes)
	second.Close()

	// 旧 response ID 只恢复前缀，缓存仍应按完整历史记账。
	history, err := manager.GetOrCreateSessionForConversation(ctx, "r1", conversationID)
	require.NoError(t, err)
	require.Len(t, history.Messages, 1)
	require.Equal(t, fullBytes, manager.loadedBytes)

	manager.mu.Lock()
	manager.maxLoadedBytes = 1
	manager.pruneCacheLocked("")
	manager.mu.Unlock()
	require.Empty(t, manager.sessions)
	require.Zero(t, manager.loadedBytes)
	restored, err := manager.BeginTurn(ctx, "r1", conversationID)
	require.NoError(t, err)
	t.Cleanup(restored.Close)
	require.Len(t, restored.Snapshot.Messages, 1)
	require.Equal(t, "first", restored.Snapshot.Messages[0].Content)
	require.Empty(t, manager.sessions)
	require.Zero(t, manager.loadedBytes)
	require.Equal(t, 1, manager.CacheStatus().ActiveTurns)
	restored.Close()
	require.Zero(t, manager.loadedBytes)
}

func TestHistoryCloneOwnsNestedAndOpaqueFields(t *testing.T) {
	input := []types.ResponsesItem{{Type: "message", Content: []any{map[string]any{"text": "original"}}, ToolUse: &types.ToolUse{Input: map[string]any{"key": []any{"original"}}}, Extra: map[string]json.RawMessage{"opaque": json.RawMessage(`{"value":1}`)}}}
	cloned, err := cloneResponsesItems(input)
	require.NoError(t, err)
	input[0].Content.([]any)[0].(map[string]any)["text"] = "changed"
	input[0].ToolUse.Input.(map[string]any)["key"].([]any)[0] = "changed"
	input[0].Extra["opaque"][9] = '2'
	require.Equal(t, "original", cloned[0].Content.([]any)[0].(map[string]any)["text"])
	require.Equal(t, "original", cloned[0].ToolUse.Input.(map[string]any)["key"].([]any)[0])
	require.JSONEq(t, `{"value":1}`, string(cloned[0].Extra["opaque"]))
}

func TestCacheStatus_TracksPinsAndEviction(t *testing.T) {
	manager, _, _, conversationID := newTurnFixture(t)
	ctx := context.Background()
	first, err := manager.BeginTurn(ctx, "", conversationID)
	require.NoError(t, err)
	t.Cleanup(first.Close)
	require.NoError(t, first.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "history"}}, 0, false, "status-r1", "owner", false))
	second, err := manager.BeginTurn(ctx, "status-r1", conversationID)
	require.NoError(t, err)
	t.Cleanup(second.Close)
	status := manager.CacheStatus()
	require.Equal(t, 1, status.Sessions)
	require.Equal(t, 1, status.ResponseIDs)
	require.Equal(t, 1, status.ActiveSessions)
	require.Equal(t, 2, status.ActiveTurns)
	require.Equal(t, manager.loadedBytes, status.HistoryBytes)
	require.Equal(t, status.HistoryBytes, status.PinnedBytes, "同一缓存不应按租约数重复记账")
	initialSnapshotBytes := sessionCacheBytes(first.Snapshot)
	secondSnapshotBytes := sessionCacheBytes(second.Snapshot)
	require.Equal(t, initialSnapshotBytes+secondSnapshotBytes, status.ActiveSnapshotBytes)
	first.Close()
	require.Equal(t, 1, manager.CacheStatus().ActiveTurns)
	require.Equal(t, secondSnapshotBytes, manager.CacheStatus().ActiveSnapshotBytes)
	manager.mu.Lock()
	manager.maxLoadedBytes = 1
	manager.mu.Unlock()
	second.Close()
	status = manager.CacheStatus()
	require.Zero(t, status.Sessions)
	require.Zero(t, status.HistoryBytes)
	require.Zero(t, status.ResponseIDs)
	require.Zero(t, status.ActiveTurns)
	require.Zero(t, status.PinnedBytes)
	require.Zero(t, status.ActiveSnapshotBytes)
}

func TestCacheBudget_InMemoryHistoryRemainsRecoverable(t *testing.T) {
	manager := newSessionManager(time.Hour, 0, 0, nil)
	manager.maxLoadedBytes = 1
	ctx := context.Background()
	turn, err := manager.BeginTurn(ctx, "", "conversation")
	require.NoError(t, err)
	t.Cleanup(turn.Close)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "history"}}, 0, false, "response", "owner", false))
	turn.Close()
	restored, err := manager.BeginTurn(ctx, "response", "conversation")
	require.NoError(t, err)
	t.Cleanup(restored.Close)
	require.Len(t, restored.Snapshot.Messages, 1)
	require.Equal(t, "history", restored.Snapshot.Messages[0].Content)
	require.NotEmpty(t, manager.sessions, "纯内存模式没有磁盘副本，不能按热缓存预算丢失历史")
}
