package forest

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/protocol/tokenusage"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func TestDatabase_RebuildsOnlyOldForestsAndPreservesBoundary(t *testing.T) {
	ctx := context.Background()
	at := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC).UnixMilli()
	for _, old := range []string{"", `CREATE TABLE trees(id INTEGER PRIMARY KEY); INSERT INTO trees VALUES(1); CREATE TABLE islands(id INTEGER);`, `CREATE TABLE trees(id INTEGER); CREATE TABLE forest_meta(id INTEGER PRIMARY KEY,schema INTEGER); INSERT INTO forest_meta VALUES(1,1);`} {
		t.Run(old, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "forest.db")
			if old != "" {
				db, err := sqlitedb.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := db.Exec(old); err != nil {
					t.Fatal(err)
				}
				if err := db.Close(); err != nil {
					t.Fatal(err)
				}
			}
			usage := &testUsage{credits: []tokenusage.Credit{{Cursor: 7, Tokens: 20000, At: at}}}
			db, err := openDatabase(ctx, path, usage)
			if err != nil {
				t.Fatal(err)
			}
			var version int
			var until, cursor, checked, count int64
			var identity string
			if err := db.QueryRow(`SELECT schema,replay_until,replay_cursor,(SELECT checked_usage FROM forest_activity),(SELECT COUNT(*) FROM trees),(SELECT value FROM forest_identity) FROM forest_meta`).Scan(&version, &until, &cursor, &checked, &count, &identity); err != nil {
				t.Fatal(err)
			}
			if version != 2 || until != at || cursor != 7 || checked != at || count != 0 {
				t.Fatalf("错误边界: %d %d %d %d %d", version, until, cursor, checked, count)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			usage.activityErr = errors.New("不应重新查询账本")
			db, err = openDatabase(ctx, path, usage)
			if err != nil {
				t.Fatal(err)
			}
			var reopened string
			if err := db.QueryRow(`SELECT value FROM forest_identity`).Scan(&reopened); err != nil {
				t.Fatal(err)
			}
			if reopened != identity {
				t.Fatal("新版库被重建")
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDatabase_LedgerFailureLeavesOldDataUntouched(t *testing.T) {
	path := filepath.Join(t.TempDir(), "forest.db")
	db, err := sqlitedb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE trees(id INTEGER); CREATE TABLE growth(id INTEGER); INSERT INTO trees VALUES(42)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("ledger unavailable")
	if _, err := openDatabase(context.Background(), path, testUsage{activityErr: sentinel}); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	db, err = sqlitedb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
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
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE timer_segments`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = openDatabase(ctx, path, testUsage{})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var exists int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='timer_segments'`).Scan(&exists); err != nil || exists != 1 {
		t.Fatalf("v2 重开未补齐缺失表: %d %v", exists, err)
	}
}

func TestDatabase_RejectsUnrecognizedSQLiteFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "other.db")
	db, err := sqlitedb.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE trees(id INTEGER); INSERT INTO trees VALUES(7)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := openDatabase(context.Background(), path, testUsage{}); err == nil {
		t.Fatal("仅有陌生 trees 表的文件不应被当成旧版森林删除")
	}
}
