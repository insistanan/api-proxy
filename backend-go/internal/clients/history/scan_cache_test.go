package history

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHistoryScanCacheRefreshesCodexTitles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	require.NoError(t, os.Mkdir(filepath.Join(root, "sessions"), 0700))
	path := filepath.Join(root, "sessions", "session.jsonl")
	require.NoError(t, os.WriteFile(path, []byte("{\"type\":\"session_meta\",\"payload\":{\"id\":\"s\"}}\n"), 0600))
	index := filepath.Join(root, "session_index.jsonl")
	require.NoError(t, os.WriteFile(index, []byte("{\"id\":\"s\",\"thread_name\":\"indexed\"}\n"), 0600))
	service := New()
	for range 2 {
		listing, err := service.List(context.Background(), "codex")
		require.NoError(t, err)
		require.Len(t, listing.Sessions, 1)
		require.Equal(t, "indexed", listing.Sessions[0].Title)
	}
	require.NoError(t, os.WriteFile(index, nil, 0600))
	listing, err := service.List(context.Background(), "codex")
	require.NoError(t, err)
	require.Equal(t, "s", listing.Sessions[0].Title, "索引删除标题后应恢复文件摘要标题")
}

func TestHistoryScanCacheRefreshesOpenCodeWALAndInvalidation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	require.NoError(t, os.Mkdir(filepath.Join(root, "opencode"), 0700))
	path := filepath.Join(root, "opencode", "opencode.db")
	t.Setenv("OPENCODE_DB", path)
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.Exec(`PRAGMA journal_mode=WAL;
		CREATE TABLE session(id TEXT, title TEXT, directory TEXT, time_updated INTEGER);
		INSERT INTO session VALUES('s','before','project',1)`)
	require.NoError(t, err)
	service := New()
	for range 2 {
		listing, err := service.List(context.Background(), "opencode")
		require.NoError(t, err)
		require.Len(t, listing.Sessions, 1)
		require.Equal(t, "before", listing.Sessions[0].Title)
	}
	_, err = db.Exec(`UPDATE session SET title='after',time_updated=2`)
	require.NoError(t, err)
	listing, err := service.List(context.Background(), "opencode")
	require.NoError(t, err)
	require.Equal(t, "after", listing.Sessions[0].Title)
	service.scanMu.Lock()
	service.invalidateHistory("opencode")
	service.scanMu.Unlock()
	listing, err = service.List(context.Background(), "opencode")
	require.NoError(t, err)
	require.Len(t, listing.Sessions, 1, "快照失效后不能复用已清除的摘要集合")

	t.Setenv("OPENCODE_DB", filepath.Join(root, "missing.db"))
	listing, err = service.List(context.Background(), "opencode")
	require.NoError(t, err)
	require.Empty(t, listing.Sessions)
	t.Setenv("OPENCODE_DB", path)
	listing, err = service.List(context.Background(), "opencode")
	require.NoError(t, err)
	require.Len(t, listing.Sessions, 1, "数据库重新出现后应重新查询，不能复用空快照")
	require.Equal(t, "after", listing.Sessions[0].Title)
}
