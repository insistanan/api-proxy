package insights

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func openTestStore(t *testing.T, path string) *Store {
	t.Helper()
	store, err := Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	return store
}

func openTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return db
}

func TestStore_PersistsMaterialsMediaAndCursorAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nested", "insights.db")
	store, err := Open(ctx, path)
	require.NoError(t, err)
	cursor, err := store.ExtractCursor(ctx)
	require.NoError(t, err)
	require.Equal(t, ExtractCursor{}, cursor)
	tx, err := store.db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer sqlitedb.Rollback(tx, "InsightsTest")
	_, err = tx.ExecContext(ctx, `INSERT INTO sessions(session_key, title) VALUES ('chat:one', '中文素材')`)
	require.NoError(t, err)
	_, err = tx.ExecContext(ctx, `INSERT INTO turns(session_key, turn_no, user_text) VALUES ('chat:one', 1, '请继续实施')`)
	require.NoError(t, err)
	picture := []byte{0, 1, 127, 255}
	_, err = tx.ExecContext(ctx, `INSERT INTO media(media_id, mime, bytes, data) VALUES ('image', 'image/webp', ?, ?)`, len(picture), picture)
	require.NoError(t, err)
	want := ExtractCursor{StartedAt: 1796515200000, RequestID: "request-中文"}
	require.NoError(t, saveExtractCursor(ctx, tx, want))
	require.NoError(t, tx.Commit())
	require.NoError(t, store.Close())

	store = openTestStore(t, path)
	cursor, err = store.ExtractCursor(ctx)
	require.NoError(t, err)
	require.Equal(t, want, cursor)
	var title, user, tools, filtered string
	err = store.db.QueryRow(`SELECT s.title, t.user_text, t.tool_names_json, t.filtered_json FROM sessions s JOIN turns t USING(session_key)`).Scan(&title, &user, &tools, &filtered)
	require.NoError(t, err)
	require.Equal(t, "中文素材", title)
	require.Equal(t, "请继续实施", user)
	require.Equal(t, "[]", tools)
	require.Equal(t, "[]", filtered)
	var data []byte
	require.NoError(t, store.db.QueryRow(`SELECT data FROM media WHERE media_id='image'`).Scan(&data))
	require.Equal(t, picture, data)
	var version string
	require.NoError(t, store.db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&version))
	require.Equal(t, "1", version)
	var count int
	require.NoError(t, store.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&count))
	require.Equal(t, 14, count)
	_, err = store.db.Exec(`INSERT INTO turns(session_key, turn_no) VALUES ('chat:one', 1)`)
	require.Error(t, err, "轮次主键必须阻止重复写入")
}

func TestStore_MigrationAddsColumnsWithoutChangingExistingData(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "insights.db")
	db := openTestDB(t, path)
	_, err := db.Exec(`
		CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO meta VALUES ('schema_version', '0'), ('extract_cursor', '{"startedAt":100,"requestId":"r1"}'), ('custom', '保留');
		CREATE TABLE sessions(session_key TEXT PRIMARY KEY, title TEXT NOT NULL, custom_note TEXT);
		INSERT INTO sessions VALUES ('messages:s1', '旧标题', '旧备注');
		CREATE TABLE turns(session_key TEXT NOT NULL, turn_no INTEGER NOT NULL, user_text TEXT NOT NULL, PRIMARY KEY(session_key, turn_no));
		INSERT INTO turns VALUES ('messages:s1', 1, '旧输入');
	`)
	require.NoError(t, err)
	store := openTestStore(t, path)
	for range 2 {
		require.NoError(t, initialize(ctx, store.db), "重复迁移应保持数据")
	}
	cursor, err := store.ExtractCursor(ctx)
	require.NoError(t, err)
	require.Equal(t, ExtractCursor{StartedAt: 100, RequestID: "r1"}, cursor)
	var title, note, reason, tools string
	var turns int
	err = store.db.QueryRow(`SELECT title, custom_note, incomplete_reason, user_turns FROM sessions WHERE session_key='messages:s1'`).Scan(&title, &note, &reason, &turns)
	require.NoError(t, err)
	require.Equal(t, "旧标题", title)
	require.Equal(t, "旧备注", note)
	require.Empty(t, reason)
	require.Zero(t, turns)
	require.NoError(t, store.db.QueryRow(`SELECT tool_names_json FROM turns`).Scan(&tools))
	require.Equal(t, "[]", tools)
	var custom string
	require.NoError(t, store.db.QueryRow(`SELECT value FROM meta WHERE key='custom'`).Scan(&custom))
	require.Equal(t, "保留", custom)
}

func TestStore_MigrationFailureRollsBackDDLAndVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "insights.db")
	db := openTestDB(t, path)
	_, err := db.Exec(`
		CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL);
		INSERT INTO meta VALUES ('schema_version', '0'), ('extract_cursor', '{"startedAt":100,"requestId":"r1"}');
		CREATE TABLE sessions(session_key TEXT PRIMARY KEY);
		INSERT INTO sessions VALUES ('keep');
		CREATE TABLE jobs(job_id TEXT);
	`)
	require.NoError(t, err)
	store, err := Open(context.Background(), path)
	require.ErrorContains(t, err, "主键")
	require.Nil(t, store)
	var version, key, cursor string
	require.NoError(t, db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&version))
	require.Equal(t, "0", version)
	require.NoError(t, db.QueryRow(`SELECT session_key FROM sessions`).Scan(&key))
	require.Equal(t, "keep", key)
	require.NoError(t, db.QueryRow(`SELECT value FROM meta WHERE key='extract_cursor'`).Scan(&cursor))
	require.JSONEq(t, `{"startedAt":100,"requestId":"r1"}`, cursor)
	var count int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM pragma_table_info('sessions') WHERE name='title'`).Scan(&count))
	require.Zero(t, count, "补列必须随事务回滚")
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='turns'`).Scan(&count))
	require.Zero(t, count, "建表必须随事务回滚")
}

func TestStore_RejectsUnsupportedOrCorruptVersion(t *testing.T) {
	for _, version := range []string{"2", "-1", "bad", ""} {
		t.Run("version="+version, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "insights.db")
			db := openTestDB(t, path)
			_, err := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
			require.NoError(t, err)
			_, err = db.Exec(`INSERT INTO meta VALUES ('schema_version', ?)`, version)
			require.NoError(t, err)
			store, err := Open(context.Background(), path)
			require.Error(t, err)
			require.Nil(t, store)
			var actual string
			require.NoError(t, db.QueryRow(`SELECT value FROM meta WHERE key='schema_version'`).Scan(&actual))
			require.Equal(t, version, actual)
			var count int
			require.NoError(t, db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='sessions'`).Scan(&count))
			require.Zero(t, count)
		})
	}
}

func TestStore_RejectsCorruptOrMissingCursorWithoutResettingIt(t *testing.T) {
	for _, raw := range []string{"missing", `bad`, `null`, `{}`, `{"startedAt":1}`, `{"startedAt":null,"requestId":"r"}`, `{"startedAt":-1,"requestId":"r"}`, `{"startedAt":1,"requestId":""}`} {
		t.Run(raw, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "insights.db")
			db := openTestDB(t, path)
			_, err := db.Exec(`CREATE TABLE meta(key TEXT PRIMARY KEY, value TEXT NOT NULL); INSERT INTO meta VALUES ('schema_version', '1')`)
			require.NoError(t, err)
			if raw != "missing" {
				_, err = db.Exec(`INSERT INTO meta VALUES ('extract_cursor', ?)`, raw)
				require.NoError(t, err)
			}
			store, err := Open(context.Background(), path)
			require.Error(t, err)
			require.Nil(t, store)
			var actual string
			err = db.QueryRow(`SELECT value FROM meta WHERE key='extract_cursor'`).Scan(&actual)
			if raw == "missing" {
				require.ErrorIs(t, err, sql.ErrNoRows)
			} else {
				require.NoError(t, err)
				require.Equal(t, raw, actual)
			}
		})
	}
}

func TestStore_CancelledMigrationReturnsContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store, err := Open(ctx, filepath.Join(t.TempDir(), "insights.db"))
	require.ErrorIs(t, err, context.Canceled)
	require.Nil(t, store)
}
