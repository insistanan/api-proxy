package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func newItemsStore(t *testing.T) *sqliteStore {
	t.Helper()
	store, err := newSQLiteStore(filepath.Join(t.TempDir(), "items.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.close() })
	return store
}

func textItems(prefix string, n int) []types.ResponsesItem {
	items := make([]types.ResponsesItem, n)
	for i := range items {
		items[i] = types.ResponsesItem{Type: "message", Content: fmt.Sprintf("%s-%d", prefix, i)}
	}
	return items
}

func requireContents(t *testing.T, items []types.ResponsesItem, want ...string) {
	t.Helper()
	require.Len(t, items, len(want))
	for i := range want {
		require.Equal(t, want[i], items[i].Content)
	}
}

func itemRowCount(t *testing.T, store *sqliteStore, sessionID string) int {
	t.Helper()
	var count int
	require.NoError(t, store.db.QueryRow(`SELECT COUNT(*) FROM response_session_items WHERE session_id=?`, sessionID).Scan(&count))
	return count
}

// 追加提交 base 之前的条目在库里保持不动；只写新增条目，读回与内存一致。
func commitAppend(t *testing.T, store *sqliteStore, session *Session, added []types.ResponsesItem) {
	t.Helper()
	base := len(session.Messages)
	session.Messages = append(append([]types.ResponsesItem{}, session.Messages...), added...)
	items, err := encodeHistoryItems(added, base)
	require.NoError(t, err)
	expected := session.Version
	session.Version++
	require.NoError(t, store.commit(context.Background(), session, historyWrite{base: base, items: items}, expected, false, "", "", ""))
}

func TestIncrementalCommitAppendsOnlyNewItems(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()
	session := &Session{ID: "s", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, session, 0, nil)
	require.NoError(t, err)
	commitAppend(t, store, session, textItems("a", 2))
	// 篡改已落库的第 0 条：增量提交不应重写它，借此证明只写了新增部分。
	_, err = store.db.Exec(`UPDATE response_session_items SET item_json='{"type":"message","content":"kept"}' WHERE session_id='s' AND seq=0`)
	require.NoError(t, err)
	commitAppend(t, store, session, textItems("b", 1))

	loaded, err := store.load(ctx, `WHERE rs.id=?`, "s")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "kept", "a-1", "b-0")
	require.Equal(t, 3, itemRowCount(t, store, "s"))
	var count int
	require.NoError(t, store.db.QueryRow(`SELECT message_count FROM response_sessions WHERE id='s'`).Scan(&count))
	require.Equal(t, 3, count)
}

// 旧格式行首次提交时整份转存为逐条格式，之后按新格式读取。
func TestLegacyJSONRowMigratesOnFirstCommit(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath, backupPath := filepath.Join(dir, "sessions.db"), filepath.Join(dir, "before-upgrade.db")
	legacy, err := sqlitedb.Open(dbPath)
	require.NoError(t, err)
	defer legacy.Close()
	_, err = legacy.Exec(`CREATE TABLE response_sessions (
		id TEXT PRIMARY KEY, conversation_id TEXT NOT NULL DEFAULT '', messages_json TEXT NOT NULL DEFAULT '[]',
		last_response_id TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, last_access_at INTEGER NOT NULL,
		total_tokens INTEGER NOT NULL DEFAULT 0, has_vision_content INTEGER NOT NULL DEFAULT 0, version INTEGER NOT NULL DEFAULT 0
	)`)
	require.NoError(t, err)
	_, err = legacy.Exec(`INSERT INTO response_sessions(id,messages_json,created_at,last_access_at,version) VALUES ('legacy','[{"type":"message","content":"old"}]',1,?,1)`, time.Now().Unix())
	require.NoError(t, err)
	require.NoError(t, legacy.Close())
	backup, err := os.ReadFile(dbPath)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(backupPath, backup, 0600))

	store, err := newSQLiteStore(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.close() })
	session, err := store.load(ctx, `WHERE rs.id=?`, "legacy")
	require.NoError(t, err)
	requireContents(t, session.Messages, "old")

	commitAppend(t, store, session, textItems("new", 1))

	loaded, err := store.load(ctx, `WHERE rs.id=?`, "legacy")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "old", "new-0")
	var format int
	var messages string
	require.NoError(t, store.db.QueryRow(`SELECT history_format, messages_json FROM response_sessions WHERE id='legacy'`).Scan(&format, &messages))
	require.Equal(t, historyFormatItems, format)
	require.Equal(t, "[]", messages)

	// 回退须读升级前的备份。旧查询在新库中只会看到上面断言的空数组。
	rollback, err := sqlitedb.Open(backupPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rollback.Close() })
	require.NoError(t, rollback.QueryRow(`SELECT messages_json FROM response_sessions WHERE id='legacy'`).Scan(&messages))
	history, err := decodeSessionHistory(messages)
	require.NoError(t, err)
	requireContents(t, history, "old")
}

// 同一父版本的第二次提交另存为分支，分支与原会话共享公共前缀，原会话不受影响。
func TestBranchCommitSharesOriginalPrefix(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()
	session := &Session{ID: "s", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, session, 0, nil)
	require.NoError(t, err)
	commitAppend(t, store, session, textItems("a", 2))
	parent := *session
	commitAppend(t, store, session, textItems("left", 1))

	branch := parent
	commitAppend(t, store, &branch, textItems("right", 1))
	require.NotEqual(t, "s", branch.ID)

	left, err := store.load(ctx, `WHERE rs.id=?`, "s")
	require.NoError(t, err)
	requireContents(t, left.Messages, "a-0", "a-1", "left-0")
	right, err := store.load(ctx, `WHERE rs.id=?`, branch.ID)
	require.NoError(t, err)
	requireContents(t, right.Messages, "a-0", "a-1", "right-0")
	var parentID string
	var prefix int
	require.NoError(t, store.db.QueryRow(`SELECT parent_id, prefix_count FROM response_sessions WHERE id=?`, branch.ID).Scan(&parentID, &prefix))
	require.Equal(t, "s", parentID)
	require.Equal(t, 2, prefix)
	require.Equal(t, 1, itemRowCount(t, store, branch.ID))
}

// replace 整份重写：旧条目全部清掉，不残留超出新长度的序号。
func TestReplaceCommitRewritesAllItems(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()
	session := &Session{ID: "s", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, session, 0, nil)
	require.NoError(t, err)
	commitAppend(t, store, session, textItems("a", 3))
	session.Messages = textItems("c", 1)
	items, err := encodeHistoryItems(session.Messages, 0)
	require.NoError(t, err)
	expected := session.Version
	session.Version++
	require.NoError(t, store.commit(ctx, session, historyWrite{items: items}, expected, true, "", "", ""))

	loaded, err := store.load(ctx, `WHERE rs.id=?`, "s")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "c-0")
	require.Equal(t, 1, itemRowCount(t, store, "s"))
}

// 清理按条数上限淘汰新格式会话时，条目行一并删除。
func TestPruneByMessageCountRemovesItems(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()
	session := &Session{ID: "s", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, session, 0, nil)
	require.NoError(t, err)
	commitAppend(t, store, session, textItems("a", 2))

	removed, err := store.prune(ctx, time.Time{}, 1, 0, []string{})
	require.NoError(t, err)
	require.Equal(t, []string{"s"}, removed)
	require.Equal(t, 0, itemRowCount(t, store, "s"))
}
