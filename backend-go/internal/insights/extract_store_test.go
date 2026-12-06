package insights

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func requestTranscript(texts ...string) Transcript {
	messages := []Message{}
	for _, text := range texts {
		messages = append(messages, Message{Role: "user", Blocks: []Block{{Kind: "text", Text: text}}})
	}
	return BuildTranscript(messages)
}

func storedTestTurns(t *testing.T, store *Store) []Turn {
	t.Helper()
	tx, err := store.db.BeginTx(context.Background(), nil)
	require.NoError(t, err)
	defer sqlitedb.Rollback(tx, "InsightsTest")
	turns, err := loadTurns(context.Background(), tx, "chat:s")
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	return turns
}

func TestExtraction_OverlapsCompletesRepliesAndIsIdempotent(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	first := ExtractedRequest{RequestID: "r1", SessionKey: "chat:s", APIType: "chat", StartedAt: 100, Transcript: requestTranscript("目标", "继续")}
	first.Models = []ModelObservation{{Kind: "chat", ChannelID: "channel", ResolvedModel: "gpt-5", RequestedModel: "alias", Success: true}}
	require.NoError(t, store.ApplyExtractBatch(ctx, []ExtractedRequest{first}, ExtractCursor{100, "r1"}))
	second := first
	second.RequestID, second.StartedAt = "r2", 200
	second.Transcript = BuildTranscript([]Message{
		{Role: "user", Blocks: []Block{{Kind: "text", Text: "继续"}}},
		{Role: "assistant", Blocks: []Block{{Kind: "text", Text: "上一轮完整回复"}, {Kind: "tool_call", Name: "read"}}},
		{Role: "user", Blocks: []Block{{Kind: "text", Text: "验收"}}},
	})
	require.NoError(t, store.ApplyExtractBatch(ctx, []ExtractedRequest{first, second}, ExtractCursor{200, "r2"}))
	for range 2 {
		require.NoError(t, store.ApplyExtractBatch(ctx, []ExtractedRequest{first, second}, ExtractCursor{200, "r2"}))
	}
	turns := storedTestTurns(t, store)
	require.Len(t, turns, 3)
	require.Equal(t, "上一轮完整回复", turns[1].AssistantText)
	require.Equal(t, []string{"read"}, turns[1].ToolNames)
	require.Equal(t, "r1", turns[1].RequestID)
	require.Equal(t, "r2", turns[2].RequestID)
	var requests, userTurns, success int
	var model, member string
	require.NoError(t, store.db.QueryRow(`SELECT request_count, user_turns, top_model, member_key FROM sessions`).Scan(&requests, &userTurns, &model, &member))
	require.Equal(t, 2, requests)
	require.Equal(t, 3, userTurns)
	require.Equal(t, "gpt-5", model)
	require.Equal(t, "gpt", member)
	require.NoError(t, store.db.QueryRow(`SELECT success FROM session_models`).Scan(&success))
	require.Equal(t, 2, success)
}

func TestExtraction_SeparatesTruncationResetAndRewrittenHistory(t *testing.T) {
	for _, test := range []struct {
		name       string
		truncated  bool
		reset      bool
		messages   int
		incomplete bool
		reason     string
		resets     int
	}{
		{"truncated", true, false, 4, true, "日志正文被截断，部分轮次缺失", 0},
		{"resetMarker", false, true, 4, false, "", 1},
		{"shorterHistory", false, false, 1, false, "", 1},
		{"rewritten", false, false, 4, false, "历史被改写", 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
			first := ExtractedRequest{RequestID: "r1", SessionKey: "chat:s", StartedAt: 100, Transcript: requestTranscript("旧目标", "旧补充")}
			second := ExtractedRequest{RequestID: "r2", SessionKey: "chat:s", StartedAt: 200, Truncated: test.truncated, Transcript: requestTranscript("新历史")}
			second.Transcript.ContextReset, second.Transcript.MessageCount = test.reset, test.messages
			require.NoError(t, store.ApplyExtractBatch(context.Background(), []ExtractedRequest{first, second}, ExtractCursor{200, "r2"}))
			var incomplete bool
			var reason string
			var resets int
			require.NoError(t, store.db.QueryRow(`SELECT incomplete, incomplete_reason, context_resets FROM sessions`).Scan(&incomplete, &reason, &resets))
			require.Equal(t, test.incomplete, incomplete)
			require.Equal(t, test.reason, reason)
			require.Equal(t, test.resets, resets)
			require.Len(t, storedTestTurns(t, store), 3)
		})
	}
}

func TestExtraction_FailureRollsBackTurnsModelsAndCursor(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	request := ExtractedRequest{RequestID: "r1", SessionKey: "chat:s", StartedAt: 100, Transcript: requestTranscript("输入")}
	request.Models = []ModelObservation{{ChannelID: "", ResolvedModel: "gpt-5"}}
	require.Error(t, store.ApplyExtractBatch(context.Background(), []ExtractedRequest{request}, ExtractCursor{100, "r1"}))
	cursor, err := store.ExtractCursor(context.Background())
	require.NoError(t, err)
	require.Equal(t, ExtractCursor{}, cursor)
	require.Empty(t, storedTestTurns(t, store))
	var count int
	require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM sessions`).Scan(&count))
	require.Zero(t, count)
}

func TestExtraction_SubagentFlagPersistsForEntireSession(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	first := ExtractedRequest{RequestID: "r1", SessionKey: "chat:s", StartedAt: 100, AgentID: "agent", Transcript: requestTranscript("子代理输入")}
	second := ExtractedRequest{RequestID: "r2", SessionKey: "chat:s", StartedAt: 200, Transcript: requestTranscript("仍属于子代理")}
	require.NoError(t, store.ApplyExtractBatch(context.Background(), []ExtractedRequest{first, second}, ExtractCursor{200, "r2"}))
	var subagent bool
	require.NoError(t, store.db.QueryRow(`SELECT subagent FROM sessions`).Scan(&subagent))
	require.True(t, subagent)
	require.Empty(t, storedTestTurns(t, store))
}

func TestExtraction_ResetMarkerCountsOnceAcrossSubsequentRequests(t *testing.T) {
	store := openTestStore(t, filepath.Join(t.TempDir(), "insights.db"))
	first := ExtractedRequest{RequestID: "r1", SessionKey: "chat:s", StartedAt: 100, Transcript: requestTranscript("旧目标")}
	second := ExtractedRequest{RequestID: "r2", SessionKey: "chat:s", StartedAt: 200, Transcript: requestTranscript("续写后一")}
	second.Transcript.ContextReset, second.Transcript.MessageCount = true, 2
	third := ExtractedRequest{RequestID: "r3", SessionKey: "chat:s", StartedAt: 300, Transcript: requestTranscript("续写后一", "续写后二")}
	third.Transcript.ContextReset, third.Transcript.MessageCount = true, 4
	require.NoError(t, store.ApplyExtractBatch(context.Background(), []ExtractedRequest{first, second, third}, ExtractCursor{300, "r3"}))
	var resets int
	require.NoError(t, store.db.QueryRow(`SELECT context_resets FROM sessions WHERE session_key='chat:s'`).Scan(&resets))
	require.Equal(t, 1, resets)
	require.Len(t, storedTestTurns(t, store), 3)
}
