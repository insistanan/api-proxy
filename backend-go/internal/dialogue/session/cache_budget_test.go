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
	manager, err := NewPersistentSessionManager(filepath.Join(t.TempDir(), "sessions.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	defer manager.Stop()
	manager.maxLoadedBytes = 1024
	ctx := context.Background()
	turn, err := manager.BeginTurn(ctx, "", "conversation")
	require.NoError(t, err)
	body := strings.Repeat("完整历史", 1024)
	require.NoError(t, turn.Commit(ctx, []types.ResponsesItem{{Type: "message", Role: "assistant", Content: body}}, 0, false, "response", "", false))
	require.NotNil(t, manager.sessions[turn.Snapshot.ID], "活动会话不能被淘汰")
	turn.Close()
	require.Zero(t, manager.loadedBytes)
	require.Empty(t, manager.sessions)
	require.Empty(t, manager.responseMapping)
	restored, err := manager.BeginTurn(ctx, "response", "conversation")
	require.NoError(t, err)
	require.Equal(t, body, restored.Snapshot.Messages[0].Content)
	restored.Close()
	require.Zero(t, manager.loadedBytes)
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
	require.Equal(t, fullBytes, manager.loadedBytes)
	require.Equal(t, fullBytes, manager.sessionBytes[id])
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
	first.Close()
	require.Equal(t, 1, manager.CacheStatus().ActiveTurns)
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
}
