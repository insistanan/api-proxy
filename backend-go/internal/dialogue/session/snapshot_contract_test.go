package session

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestSessionSnapshotsOwnAllItemData(t *testing.T) {
	m, err := NewPersistentSessionManager(filepath.Join(t.TempDir(), "session.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(m.Stop)
	sess, err := m.GetOrCreateSessionForConversation(context.Background(), "", "conversation")
	require.NoError(t, err)
	item := types.ResponsesItem{Type: "web_search_call", Action: map[string]interface{}{"query": "original"}, Extra: map[string]json.RawMessage{"results": json.RawMessage(`["original"]`)}}
	require.NoError(t, commitFixtureTurn(m, sess, []types.ResponsesItem{item}, 0, false, "response"))
	item.Action.(map[string]interface{})["query"] = "caller mutation"
	item.Extra["results"][2] = 'X'
	snapshot, err := m.GetSession(sess.ID)
	require.NoError(t, err)
	require.Equal(t, "original", snapshot.Messages[0].Action.(map[string]interface{})["query"])
	require.Equal(t, `["original"]`, string(snapshot.Messages[0].Extra["results"]))
	snapshot.Messages[0].Action.(map[string]interface{})["query"] = "reader mutation"
	again, err := m.GetSession(sess.ID)
	require.NoError(t, err)
	require.Equal(t, "original", again.Messages[0].Action.(map[string]interface{})["query"])
}

func TestSessionRejectsUnserializableInputWithoutChangingHistory(t *testing.T) {
	m, err := NewPersistentSessionManager(filepath.Join(t.TempDir(), "session.db"), time.Hour, 0, 0)
	require.NoError(t, err)
	t.Cleanup(m.Stop)
	sess, err := m.GetOrCreateSessionForConversation(context.Background(), "", "conversation")
	require.NoError(t, err)
	err = commitFixtureTurn(m, sess, []types.ResponsesItem{{Type: "message", Content: make(chan int)}}, 0, false, "response")
	require.Error(t, err)
	again, err := m.GetSession(sess.ID)
	require.NoError(t, err)
	require.Empty(t, again.Messages)
}

func TestCommittedHistoryDoesNotRetainTurnSnapshotReferences(t *testing.T) {
	m, _, _, id := newTurnFixture(t)
	ctx := context.Background()
	first, err := m.BeginTurn(ctx, "", id)
	require.NoError(t, err)
	require.NoError(t, first.Commit(ctx, []types.ResponsesItem{{Type: "web_search_call", Action: map[string]interface{}{"query": "original"}, Extra: map[string]json.RawMessage{"result": json.RawMessage(`["original"]`)}}}, 0, false, "r1", "owner", false))
	first.Close()
	second, err := m.BeginTurn(ctx, "r1", id)
	require.NoError(t, err)
	defer second.Close()
	require.NoError(t, second.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "next"}}, 0, false, "r2", "owner", false))
	second.Snapshot.Messages[0].Action.(map[string]interface{})["query"] = "mutated after commit"
	second.Snapshot.Messages[0].Extra["result"][2] = 'X'
	current, err := m.GetOrCreateSessionForConversation(ctx, "r2", id)
	require.NoError(t, err)
	require.Equal(t, "original", current.Messages[0].Action.(map[string]interface{})["query"])
	require.JSONEq(t, `["original"]`, string(current.Messages[0].Extra["result"]))
}

func TestCommittedHistory_PreservesJSONTextEncoding(t *testing.T) {
	m, _, db, id := newTurnFixture(t)
	ctx := context.Background()
	turn, err := m.BeginTurn(ctx, "", id)
	require.NoError(t, err)
	t.Cleanup(turn.Close)
	items := []types.ResponsesItem{
		{Type: "message", Role: "user", Content: "中文 <script> & \"引用\"\n下一行"},
		{Type: "reasoning", EncryptedContent: "opaque\nmaterial", Extra: map[string]json.RawMessage{"future": json.RawMessage(`{"id":9007199254740993,"value":"<>&"}`)}},
		{Type: "function_call", CallID: "call", Name: "exec", Arguments: `{"text":"中文\n<>&"}`},
	}
	require.NoError(t, turn.Commit(ctx, items, 0, false, "encoded-response", "owner", false))
	var storageType, stored string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT typeof(messages_json), messages_json FROM response_sessions WHERE id=?`, turn.Snapshot.ID).Scan(&storageType, &stored))
	require.Equal(t, "text", storageType)
	expected, err := json.Marshal(items)
	require.NoError(t, err)
	require.Equal(t, string(expected), stored, "转义、扩展字段及末尾格式必须与原编码一致")

	// 淘汰缓存后，仍能通过 response ID 恢复完整历史与不透明材料。
	turn.Close()
	m.mu.Lock()
	m.removeCachedSessionLocked(turn.Snapshot.ID)
	m.mu.Unlock()
	restored, err := m.BeginTurn(ctx, "encoded-response", id)
	require.NoError(t, err)
	t.Cleanup(restored.Close)
	reloaded, err := json.Marshal(restored.Snapshot.Messages)
	require.NoError(t, err)
	require.Equal(t, expected, reloaded)
}

func TestUncachedHistory_OwnsMutableDataAndKeepsResponseBoundaries(t *testing.T) {
	m, _, _, id := newTurnFixture(t)
	m.maxLoadedBytes = 1
	ctx := context.Background()
	seed, err := m.BeginTurn(ctx, "", id)
	require.NoError(t, err)
	t.Cleanup(seed.Close)
	input := []types.ResponsesItem{{Type: "web_search_call", Action: map[string]any{"query": "original"}, Extra: map[string]json.RawMessage{"result": json.RawMessage(`["original"]`)}}}
	require.NoError(t, seed.Commit(ctx, input, 0, false, "r1", "owner", false))
	input[0].Action.(map[string]any)["query"] = "caller mutation"
	input[0].Extra["result"][2] = 'X'

	first, err := m.BeginTurn(ctx, "r1", id)
	require.NoError(t, err)
	t.Cleanup(first.Close)
	second, err := m.BeginTurn(ctx, "r1", id)
	require.NoError(t, err)
	t.Cleanup(second.Close)
	first.Snapshot.Messages[0].Action.(map[string]any)["query"] = "reader mutation"
	first.Snapshot.Messages[0].Extra["result"][2] = 'Y'
	require.Equal(t, "original", second.Snapshot.Messages[0].Action.(map[string]any)["query"])
	require.JSONEq(t, `["original"]`, string(second.Snapshot.Messages[0].Extra["result"]))
	require.NoError(t, second.Commit(ctx, []types.ResponsesItem{{Type: "message", Content: "next"}}, 0, false, "r2", "owner", false))
	second.Snapshot.Messages[0].Action.(map[string]any)["query"] = "mutation after commit"
	second.Snapshot.Messages[0].Extra["result"][2] = 'Z'

	old, err := m.BeginTurn(ctx, "r1", id)
	require.NoError(t, err)
	t.Cleanup(old.Close)
	require.Len(t, old.Snapshot.Messages, 1)
	old.Snapshot.Messages = append(old.Snapshot.Messages, types.ResponsesItem{Type: "message", Content: "overwrite tail"})
	current, err := m.BeginTurn(ctx, "r2", id)
	require.NoError(t, err)
	t.Cleanup(current.Close)
	require.Len(t, current.Snapshot.Messages, 2)
	require.Equal(t, "next", current.Snapshot.Messages[1].Content)
	require.Equal(t, "original", current.Snapshot.Messages[0].Action.(map[string]any)["query"])
	require.JSONEq(t, `["original"]`, string(current.Snapshot.Messages[0].Extra["result"]))
	require.Empty(t, m.sessions)
	require.Zero(t, m.loadedBytes)
}

func TestSessionHistoryEncoding_PreservesArrayAndErrorContract(t *testing.T) {
	for _, test := range []struct {
		name  string
		items []types.ResponsesItem
	}{
		{name: "nil"},
		{name: "空数组", items: []types.ResponsesItem{}},
		{name: "有效前缀后编码失败", items: []types.ResponsesItem{{Type: "message", Content: "first"}, {Type: "message", Content: make(chan int)}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			expected, expectedErr := json.Marshal(test.items)
			actual, err := encodeSessionHistory(test.items)
			if expectedErr != nil {
				require.Error(t, err)
				require.Empty(t, actual, "编码失败不能返回部分历史")
				return
			}
			require.NoError(t, err)
			require.Equal(t, string(expected), actual)
		})
	}
}

func TestSessionHistoryDecoding_PreservesStrictJSONContract(t *testing.T) {
	for _, source := range []string{
		`null`, `[]`, ` [ {"type":"message","content":"中文 <>&"}, {"type":"future_tool","payload":{"id":9007199254740993}} ] `,
		``, `{}`, `"text"`, `[null]`, `[`, `[{}] null`, `[{}]x`, `[{},]`, `null []`,
	} {
		t.Run(source, func(t *testing.T) {
			var expected []types.ResponsesItem
			expectedErr := json.Unmarshal([]byte(source), &expected)
			actual, err := decodeSessionHistory(source)
			if expectedErr != nil {
				require.Error(t, err)
				require.Nil(t, actual, "解码失败不能返回部分历史")
				return
			}
			require.NoError(t, err)
			require.Equal(t, expected, actual)
		})
	}
}
