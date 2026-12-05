package session

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// commitRoot 把会话首次提交为根（整份历史），并推进内存版本号。
func commitRoot(t *testing.T, store *sqliteStore, session *Session, items []types.ResponsesItem) {
	t.Helper()
	session.Messages = items
	encoded, err := encodeHistoryItems(items, 0)
	require.NoError(t, err)
	expected := session.Version
	session.Version++
	require.NoError(t, store.commit(context.Background(), session, historyWrite{items: encoded}, expected, false, "", "", ""))
}

// 独立轮次的第二个会话应共享上一个会话的前缀，只保存新增条目。
func TestIndependentSessionSharesPrefix(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	first := &Session{ID: "a", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, first, 0, nil)
	require.NoError(t, err)
	root := textItems("turn", 3)
	commitRoot(t, store, first, root)

	second := &Session{ID: "b", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now.Add(time.Second), LastAccessAt: now.Add(time.Second)}
	_, err = store.create(ctx, second, 0, nil)
	require.NoError(t, err)
	extended := append(append([]types.ResponsesItem{}, root...), textItems("more", 2)...)
	commitRoot(t, store, second, extended)

	var parentID string
	var prefix int
	require.NoError(t, store.db.QueryRow(`SELECT parent_id, prefix_count FROM response_sessions WHERE id='b'`).Scan(&parentID, &prefix))
	require.Equal(t, "a", parentID)
	require.Equal(t, 3, prefix)
	require.Equal(t, 2, itemRowCount(t, store, "b"), "子会话只存共享前缀之后的条目")
	require.Equal(t, 3, itemRowCount(t, store, "a"))

	loaded, err := store.load(ctx, `WHERE rs.id=?`, "b")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "turn-0", "turn-1", "turn-2", "more-0", "more-1")
}

// 重启后仍能沿父链还原完整历史。
func TestPrefixChainSurvivesReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.db")
	store, err := newSQLiteStore(path)
	require.NoError(t, err)
	ctx := context.Background()
	now := time.Now()

	first := &Session{ID: "a", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err = store.create(ctx, first, 0, nil)
	require.NoError(t, err)
	root := textItems("x", 4)
	commitRoot(t, store, first, root)

	second := &Session{ID: "b", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now.Add(time.Second), LastAccessAt: now.Add(time.Second)}
	_, err = store.create(ctx, second, 0, nil)
	require.NoError(t, err)
	commitRoot(t, store, second, append(append([]types.ResponsesItem{}, root...), textItems("y", 1)...))
	require.NoError(t, store.close())

	reopened, err := newSQLiteStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = reopened.close() })
	loaded, err := reopened.load(ctx, `WHERE rs.id=?`, "b")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "x-0", "x-1", "x-2", "x-3", "y-0")
}

// 删除父会话前必须先物化仍存活的子会话，否则子会话前缀丢失。
func TestDeletingParentMaterializesChild(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	first := &Session{ID: "a", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, first, 0, nil)
	require.NoError(t, err)
	root := textItems("base", 3)
	commitRoot(t, store, first, root)

	second := &Session{ID: "b", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now.Add(time.Second), LastAccessAt: now.Add(time.Second)}
	_, err = store.create(ctx, second, 0, nil)
	require.NoError(t, err)
	commitRoot(t, store, second, append(append([]types.ResponsesItem{}, root...), textItems("tail", 1)...))

	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	deleted, err := deleteSessionIDs(ctx, tx, []string{"a"})
	require.NoError(t, err)
	require.Equal(t, []string{"a"}, deleted)
	require.NoError(t, tx.Commit())

	var parentID string
	var prefix int
	require.NoError(t, store.db.QueryRow(`SELECT parent_id, prefix_count FROM response_sessions WHERE id='b'`).Scan(&parentID, &prefix))
	require.Empty(t, parentID, "子会话应转为根")
	require.Zero(t, prefix)
	require.Equal(t, 4, itemRowCount(t, store, "b"))

	loaded, err := store.load(ctx, `WHERE rs.id=?`, "b")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "base-0", "base-1", "base-2", "tail-0")
}

// compaction 整份重写父会话前，必须把旧前缀物化进子会话。
func TestReplacingParentDetachesChild(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	first := &Session{ID: "a", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, first, 0, nil)
	require.NoError(t, err)
	root := textItems("old", 3)
	commitRoot(t, store, first, root)

	second := &Session{ID: "b", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now.Add(time.Second), LastAccessAt: now.Add(time.Second)}
	_, err = store.create(ctx, second, 0, nil)
	require.NoError(t, err)
	commitRoot(t, store, second, append(append([]types.ResponsesItem{}, root...), textItems("tail", 1)...))

	// 模拟 compaction：父会话改写为全新的窗口。
	window := textItems("window", 2)
	encoded, err := encodeHistoryItems(window, 0)
	require.NoError(t, err)
	expected := first.Version
	first.Messages = window
	first.Version++
	require.NoError(t, store.commit(ctx, first, historyWrite{items: encoded}, expected, true, "", "", ""))

	loaded, err := store.load(ctx, `WHERE rs.id=?`, "b")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "old-0", "old-1", "old-2", "tail-0")

	compacted, err := store.load(ctx, `WHERE rs.id=?`, "a")
	require.NoError(t, err)
	requireContents(t, compacted.Messages, "window-0", "window-1")
	var prefix int
	require.NoError(t, store.db.QueryRow(`SELECT prefix_count FROM response_sessions WHERE id='b'`).Scan(&prefix))
	require.Zero(t, prefix)
}

// 损坏的父链必须显式报错，不能返回截断或半份历史。
func TestCorruptPrefixReportsError(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	first := &Session{ID: "a", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, first, 0, nil)
	require.NoError(t, err)
	root := textItems("p", 2)
	commitRoot(t, store, first, root)

	second := &Session{ID: "b", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now.Add(time.Second), LastAccessAt: now.Add(time.Second)}
	_, err = store.create(ctx, second, 0, nil)
	require.NoError(t, err)
	commitRoot(t, store, second, append(append([]types.ResponsesItem{}, root...), textItems("q", 1)...))

	_, err = store.db.Exec(`DELETE FROM response_session_items WHERE session_id='b' AND seq=2`)
	require.NoError(t, err)
	_, err = store.load(ctx, `WHERE rs.id=?`, "b")
	require.ErrorContains(t, err, "历史条数")

	_, err = store.db.Exec(`UPDATE response_sessions SET prefix_count=99 WHERE id='b'`)
	require.NoError(t, err)
	_, err = store.load(ctx, `WHERE rs.id=?`, "b")
	require.ErrorContains(t, err, "共享前缀")
}

// 父链损坏的子会话无法物化：删除父时连同它及其后代一起删除，清理不能被一条坏数据永久卡住；
// 同对话的新会话遇到坏候选时按根保存。
func TestCorruptChildIsDeletedWithParent(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	var full []types.ResponsesItem
	for index, id := range []string{"a", "b", "c"} {
		at := now.Add(time.Duration(index) * time.Second)
		session := &Session{ID: id, ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: at, LastAccessAt: at}
		_, err := store.create(ctx, session, 0, nil)
		require.NoError(t, err)
		full = append(full, textItems(id, 2)...)
		commitRoot(t, store, session, append([]types.ResponsesItem{}, full...))
	}
	// b 丢失一条自有条目：b 与依赖它的 c 都无法还原。清空 c 的历史哈希，让选父走逐条比较；
	// 哈希命中时不展开父链，新会话会挂到坏候选下，随后由清理一并删除。
	_, err := store.db.Exec(`DELETE FROM response_session_items WHERE session_id='b' AND seq=3`)
	require.NoError(t, err)
	_, err = store.db.Exec(`UPDATE response_sessions SET history_hash='' WHERE id='c'`)
	require.NoError(t, err)

	next := &Session{ID: "d", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now.Add(3 * time.Second), LastAccessAt: now.Add(3 * time.Second)}
	_, err = store.create(ctx, next, 0, nil)
	require.NoError(t, err)
	commitRoot(t, store, next, append(append([]types.ResponsesItem{}, full...), textItems("d", 1)...))
	var parentID string
	require.NoError(t, store.db.QueryRow(`SELECT parent_id FROM response_sessions WHERE id='d'`).Scan(&parentID))
	require.Empty(t, parentID, "坏候选不能作为父")

	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	deleted, err := deleteSessionIDs(ctx, tx, []string{"a"})
	require.NoError(t, err)
	require.Equal(t, []string{"a", "b", "c"}, deleted)
	require.NoError(t, tx.Commit())
	var remaining int
	require.NoError(t, store.db.QueryRow(`SELECT COUNT(*) FROM response_sessions WHERE id IN ('a','b','c')`).Scan(&remaining))
	require.Zero(t, remaining)
	loaded, err := store.load(ctx, `WHERE rs.id=?`, "d")
	require.NoError(t, err)
	require.Len(t, loaded.Messages, len(full)+1)
}

// 同版本提交的边界必须等于库中条数；不一致说明快照与持久化正文脱节，显式拒绝而不是删行重写。
func TestAppendRejectsMismatchedBoundary(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	first := &Session{ID: "a", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, first, 0, nil)
	require.NoError(t, err)
	root := textItems("step", 5)
	commitRoot(t, store, first, root)

	rewound := append(append([]types.ResponsesItem{}, root[:3]...), textItems("rewrite", 1)...)
	encoded, err := encodeHistoryItems(rewound[3:], 3)
	require.NoError(t, err)
	expected := first.Version
	first.Messages = rewound
	first.Version++
	err = store.commit(ctx, first, historyWrite{base: 3, items: encoded}, expected, false, "", "", "")
	require.ErrorContains(t, err, "提交边界")
	require.Equal(t, 5, itemRowCount(t, store, "a"))
}

// 删除链中间的会话时，只物化它的直接子会话，祖先与孙会话保持共享。
func TestDeletingMiddleOfChainKeepsDescendantsReadable(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	var full []types.ResponsesItem
	for index, id := range []string{"a", "b", "c"} {
		at := now.Add(time.Duration(index) * time.Second)
		session := &Session{ID: id, ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: at, LastAccessAt: at}
		_, err := store.create(ctx, session, 0, nil)
		require.NoError(t, err)
		full = append(full, textItems(id, 2)...)
		commitRoot(t, store, session, append([]types.ResponsesItem{}, full...))
	}

	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = deleteSessionIDs(ctx, tx, []string{"b"})
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	var parent string
	var prefix int
	require.NoError(t, store.db.QueryRow(`SELECT parent_id,prefix_count FROM response_sessions WHERE id='c'`).Scan(&parent, &prefix))
	require.Empty(t, parent)
	require.Zero(t, prefix)
	loaded, err := store.load(ctx, `WHERE rs.id=?`, "c")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "a-0", "a-1", "b-0", "b-1", "c-0", "c-1")
}

// 连续多轮独立请求应形成 a←b←c 的前缀链，而不是每轮各存一份完整历史。
func TestPrefixChainAcrossThreeRounds(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	round := func(id string, at time.Time) *Session {
		session := &Session{ID: id, ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: at, LastAccessAt: at}
		_, err := store.create(ctx, session, 0, nil)
		require.NoError(t, err)
		return session
	}
	first := round("a", now)
	head1 := textItems("a", 2)
	commitRoot(t, store, first, head1)

	second := round("b", now.Add(time.Second))
	head2 := append(append([]types.ResponsesItem{}, head1...), textItems("b", 2)...)
	commitRoot(t, store, second, head2)

	third := round("c", now.Add(2*time.Second))
	head3 := append(append([]types.ResponsesItem{}, head2...), textItems("c", 1)...)
	commitRoot(t, store, third, head3)

	var parent string
	var prefix int
	require.NoError(t, store.db.QueryRow(`SELECT parent_id,prefix_count FROM response_sessions WHERE id='b'`).Scan(&parent, &prefix))
	require.Equal(t, "a", parent)
	require.Equal(t, 2, prefix)
	require.NoError(t, store.db.QueryRow(`SELECT parent_id,prefix_count FROM response_sessions WHERE id='c'`).Scan(&parent, &prefix))
	require.Equal(t, "b", parent)
	require.Equal(t, 4, prefix)
	require.Equal(t, 2, itemRowCount(t, store, "a"))
	require.Equal(t, 2, itemRowCount(t, store, "b"))
	require.Equal(t, 1, itemRowCount(t, store, "c"))

	loaded, err := store.load(ctx, `WHERE rs.id=?`, "c")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "a-0", "a-1", "b-0", "b-1", "c-0")
}

// 增量追加后 history_hash 继续可用，下一个独立会话能直接共享完整旧历史。
func TestAppendKeepsHistoryHashForPrefixSelection(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	first := &Session{ID: "a", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
	_, err := store.create(ctx, first, 0, nil)
	require.NoError(t, err)
	root := textItems("base", 2)
	commitRoot(t, store, first, root)

	full := append(append([]types.ResponsesItem{}, root...), textItems("appended", 1)...)
	encoded, err := encodeHistoryItems(full[2:], 2)
	require.NoError(t, err)
	expected := first.Version
	first.Messages = full
	first.Version++
	require.NoError(t, store.commit(ctx, first, historyWrite{base: 2, items: encoded}, expected, false, "", "", ""))

	var hash string
	require.NoError(t, store.db.QueryRow(`SELECT history_hash FROM response_sessions WHERE id='a'`).Scan(&hash))
	require.Equal(t, extendHistoryHash("", mustEncode(t, full)), hash)

	second := &Session{ID: "b", ConversationID: "conv", Messages: []types.ResponsesItem{}, CreatedAt: now.Add(time.Second), LastAccessAt: now.Add(time.Second)}
	_, err = store.create(ctx, second, 0, nil)
	require.NoError(t, err)
	next := append(append([]types.ResponsesItem{}, full...), textItems("tail", 1)...)
	commitRoot(t, store, second, next)

	var parent string
	var prefix int
	require.NoError(t, store.db.QueryRow(`SELECT parent_id,prefix_count FROM response_sessions WHERE id='b'`).Scan(&parent, &prefix))
	require.Equal(t, "a", parent)
	require.Equal(t, 3, prefix)
	require.Equal(t, 1, itemRowCount(t, store, "b"))
}

func mustEncode(t *testing.T, items []types.ResponsesItem) []string {
	t.Helper()
	encoded, err := encodeHistoryItems(items, 0)
	require.NoError(t, err)
	return encoded
}

// 多轮之后共享存储的条目总字节应等于唯一条目总量，而不是随轮次线性翻倍。
func TestPrefixSharingEliminatesDuplication(t *testing.T) {
	store := newItemsStore(t)
	ctx := context.Background()
	now := time.Now()

	var full []types.ResponsesItem
	for round := 0; round < 20; round++ {
		session := &Session{
			ID: fmt.Sprintf("s%02d", round), ConversationID: "conv", Messages: []types.ResponsesItem{},
			CreatedAt: now.Add(time.Duration(round) * time.Second), LastAccessAt: now.Add(time.Duration(round) * time.Second),
		}
		_, err := store.create(ctx, session, 0, nil)
		require.NoError(t, err)
		full = append(full, textItems(fmt.Sprintf("round%d", round), 2)...)
		commitRoot(t, store, session, append([]types.ResponsesItem{}, full...))
	}

	var rows, storedBytes int
	require.NoError(t, store.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(LENGTH(item_json)),0) FROM response_session_items`).Scan(&rows, &storedBytes))
	want := mustEncode(t, full)
	wantBytes := 0
	for _, item := range want {
		wantBytes += len(item)
	}
	require.Equal(t, len(want), rows, "每轮只应写入新增条目")
	require.Equal(t, wantBytes, storedBytes, "共享后总字节应等于唯一条目总量")
}

// 旧库补列时只回填 head_hash，既有会话保持根语义并可作为后续前缀来源。
func TestUpgradeBackfillsHeadHash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	store, err := newSQLiteStore(path)
	require.NoError(t, err)
	require.NoError(t, store.close())

	raw, err := sqlitedb.Open(path)
	require.NoError(t, err)
	_, err = raw.Exec(`DROP INDEX idx_response_sessions_head; DROP INDEX idx_response_sessions_parent`)
	require.NoError(t, err)
	for _, column := range []string{"parent_id", "prefix_count", "head_hash", "history_hash"} {
		_, err = raw.Exec(`ALTER TABLE response_sessions DROP COLUMN ` + column)
		require.NoError(t, err)
	}
	_, err = raw.Exec(`INSERT INTO response_sessions(id,conversation_id,messages_json,history_format,message_count,last_response_id,created_at,last_access_at,total_tokens,has_vision_content,version) VALUES ('legacy','conv','[]',1,1,'',?,?,0,0,1)`, time.Now().Unix(), time.Now().Unix())
	require.NoError(t, err)
	_, err = raw.Exec(`INSERT INTO response_session_items(session_id,seq,item_json) VALUES ('legacy',1,'{"type":"message","content":"head"}')`)
	require.NoError(t, err)
	_, err = newSQLiteStoreWithDB(raw)
	require.ErrorContains(t, err, "序号不连续")
	_, err = raw.Exec(`UPDATE response_session_items SET seq=0 WHERE session_id='legacy'`)
	require.NoError(t, err)
	require.NoError(t, raw.Close())

	upgraded, err := newSQLiteStore(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = upgraded.close() })
	var head string
	require.NoError(t, upgraded.db.QueryRow(`SELECT head_hash FROM response_sessions WHERE id='legacy'`).Scan(&head))
	require.NotEmpty(t, head)

	loaded, err := upgraded.load(context.Background(), `WHERE rs.id=?`, "legacy")
	require.NoError(t, err)
	requireContents(t, loaded.Messages, "head")
}
