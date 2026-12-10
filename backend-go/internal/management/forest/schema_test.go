package forest

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/sqlitedb"

	"github.com/stretchr/testify/require"
)

func TestDatabase_RebuildsOnlyOldForestsAndPreservesBoundary(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	for _, old := range []string{"", `CREATE TABLE trees(id INTEGER PRIMARY KEY); INSERT INTO trees VALUES(1); CREATE TABLE islands(id INTEGER);`, `CREATE TABLE trees(id INTEGER); CREATE TABLE forest_meta(id INTEGER PRIMARY KEY,schema INTEGER); INSERT INTO forest_meta VALUES(1,1);`} {
		t.Run(old, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "forest.db")
			if old != "" {
				db, err := sqlitedb.Open(path)
				require.NoError(t, err)
				if _, err := db.Exec(old); err != nil {
					t.Fatal(err)
				}
				require.NoError(t, db.Close())
			}
			usage := &testUsage{credits: []tokenusage.Credit{{Cursor: 7, Tokens: 20000, At: at}}}
			db, err := openDatabase(ctx, path, usage)
			require.NoError(t, err)
			var version int
			var until, cursor, checked, count int64
			var identity string
			require.NoError(t, db.QueryRow(`SELECT schema,replay_until,replay_cursor,(SELECT checked_usage FROM forest_activity),(SELECT COUNT(*) FROM trees),(SELECT value FROM forest_identity) FROM forest_meta`).Scan(&version, &until, &cursor, &checked, &count, &identity))
			require.False(t, version != 2 || until != at || cursor != 7 || checked != at || count != 0, "错误边界: %d %d %d %d %d", version, until, cursor, checked, count)
			require.NoError(t, db.Close())
			usage.activityErr = errors.New("不应重新查询账本")
			db, err = openDatabase(ctx, path, usage)
			require.NoError(t, err)
			var reopened string
			require.NoError(t, db.QueryRow(`SELECT value FROM forest_identity`).Scan(&reopened))
			require.False(t, reopened != identity, "新版库被重建")
			require.NoError(t, db.Close())
		})
	}
}

func TestDatabase_LedgerFailureLeavesOldDataUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forest.db")
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	if _, err := db.Exec(`CREATE TABLE trees(id INTEGER); CREATE TABLE growth(id INTEGER); INSERT INTO trees VALUES(42)`); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, db.Close())
	sentinel := errors.New("ledger unavailable")
	if _, err := openDatabase(context.Background(), path, testUsage{activityErr: sentinel}); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	db, err = sqlitedb.Open(path)
	require.NoError(t, err)
	defer db.Close()
	var id int
	if err := db.QueryRow(`SELECT id FROM trees`).Scan(&id); err != nil || id != 42 {
		t.Fatalf("旧数据被破坏: %d %v", id, err)
	}
}

func TestDatabase_ReopenV2AppliesIdempotentSchema(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "forest.db")
	db, err := openDatabase(ctx, path, testUsage{})
	require.NoError(t, err)
	if _, err := db.Exec(`DROP TABLE timer_segments`); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, db.Close())
	db, err = openDatabase(ctx, path, testUsage{})
	require.NoError(t, err)
	defer db.Close()
	var exists int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='timer_segments'`).Scan(&exists); err != nil || exists != 1 {
		t.Fatalf("v2 重开未补齐缺失表: %d %v", exists, err)
	}
}

func TestDatabase_RejectsUnrecognizedSQLiteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.db")
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	if _, err := db.Exec(`CREATE TABLE trees(id INTEGER); INSERT INTO trees VALUES(7)`); err != nil {
		t.Fatal(err)
	}
	require.NoError(t, db.Close())
	if _, err := openDatabase(context.Background(), path, testUsage{}); err == nil {
		t.Fatal("仅有陌生 trees 表的文件不应被当成旧版森林删除")
	}
}
