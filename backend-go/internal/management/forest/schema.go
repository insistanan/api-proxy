package forest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"os"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

const schema = `
CREATE TABLE IF NOT EXISTS forest_identity (id INTEGER PRIMARY KEY CHECK(id=1), value TEXT NOT NULL);
INSERT INTO forest_identity SELECT 1,lower(hex(randomblob(16))) WHERE NOT EXISTS(SELECT 1 FROM forest_identity);
CREATE TABLE IF NOT EXISTS forest_meta (
 id INTEGER PRIMARY KEY CHECK(id=1), schema INTEGER NOT NULL DEFAULT 2,
 replay_until INTEGER NOT NULL DEFAULT 0, replay_cursor INTEGER NOT NULL DEFAULT 0,
 terrain_seed TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 0
);
INSERT INTO forest_meta(id,terrain_seed) SELECT 1,lower(hex(randomblob(16))) WHERE NOT EXISTS(SELECT 1 FROM forest_meta);
CREATE TABLE IF NOT EXISTS growth (
 id INTEGER PRIMARY KEY CHECK(id=1), cursor INTEGER NOT NULL DEFAULT 0,
 tokens INTEGER NOT NULL DEFAULT 0, seed_progress INTEGER NOT NULL DEFAULT 0, seed_goal INTEGER NOT NULL DEFAULT 20000,
 focus INTEGER NOT NULL DEFAULT 0, rest INTEGER NOT NULL DEFAULT 0,
 level INTEGER NOT NULL DEFAULT 1, level_progress INTEGER NOT NULL DEFAULT 0, level_goal INTEGER NOT NULL DEFAULT 20000,
 baseline INTEGER NOT NULL DEFAULT 0, baseline_at INTEGER NOT NULL DEFAULT 0,
 credit_at INTEGER NOT NULL DEFAULT 0, credit_day TEXT NOT NULL DEFAULT ''
);
INSERT INTO growth(id) VALUES(1) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS trees (
 id INTEGER PRIMARY KEY, kind TEXT NOT NULL, style INTEGER NOT NULL, day TEXT NOT NULL, planted INTEGER NOT NULL,
 x REAL NOT NULL, y REAL NOT NULL, cell_x INTEGER NOT NULL, cell_y INTEGER NOT NULL,
 name TEXT NOT NULL DEFAULT '', variant INTEGER NOT NULL, asset_version INTEGER NOT NULL DEFAULT 2
);
CREATE TABLE IF NOT EXISTS tree_positions (tree_id INTEGER PRIMARY KEY REFERENCES trees(id));
CREATE TABLE IF NOT EXISTS forest_layout (id INTEGER PRIMARY KEY CHECK(id=1), version INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS forest_terrain (tier INTEGER PRIMARY KEY, variant INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS trees_day ON trees(day,id);
CREATE INDEX IF NOT EXISTS trees_cell ON trees(cell_x,cell_y);
CREATE TABLE IF NOT EXISTS discoveries (kind TEXT NOT NULL, style INTEGER NOT NULL, first_planted INTEGER NOT NULL, PRIMARY KEY(kind,style));
CREATE TABLE IF NOT EXISTS rewards (key TEXT PRIMARY KEY, points INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS forest_resources (key TEXT PRIMARY KEY, wood INTEGER NOT NULL DEFAULT 0, seeds INTEGER NOT NULL DEFAULT 0, dew INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS growth_days (day TEXT PRIMARY KEY, tokens INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS forest_events (
 key TEXT PRIMARY KEY, day TEXT NOT NULL, at_ms INTEGER NOT NULL, quiet INTEGER NOT NULL DEFAULT 0,
 title TEXT NOT NULL, story TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS forest_events_day ON forest_events(day,at_ms);
CREATE TABLE IF NOT EXISTS event_trees (event_key TEXT PRIMARY KEY REFERENCES forest_events(key), tree_id INTEGER NOT NULL REFERENCES trees(id));
CREATE TABLE IF NOT EXISTS companions (event_key TEXT PRIMARY KEY REFERENCES forest_events(key), type TEXT NOT NULL, tree_id INTEGER NOT NULL REFERENCES trees(id), round INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS companions_round_type ON companions(round,type);
CREATE TABLE IF NOT EXISTS tree_accessories (tree_id INTEGER PRIMARY KEY REFERENCES trees(id), item TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS forest_activity (id INTEGER PRIMARY KEY CHECK(id=1), last_usage INTEGER NOT NULL DEFAULT 0, checked_usage INTEGER NOT NULL DEFAULT 0);
INSERT INTO forest_activity(id) VALUES(1) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS tree_condition (
 tree_id INTEGER PRIMARY KEY REFERENCES trees(id), state TEXT NOT NULL CHECK(state IN ('healthy','damaged','destroyed')),
 revision INTEGER NOT NULL, changed_at INTEGER NOT NULL, cause_key TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS event_outcomes (
 event_key TEXT PRIMARY KEY REFERENCES forest_events(key), damaged INTEGER NOT NULL DEFAULT 0, destroyed INTEGER NOT NULL DEFAULT 0,
 restored INTEGER NOT NULL DEFAULT 0, away_days INTEGER NOT NULL DEFAULT 0, risk_percent INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS event_affected_trees (event_key TEXT NOT NULL REFERENCES forest_events(key), tree_id INTEGER NOT NULL REFERENCES trees(id), before_state TEXT NOT NULL, after_state TEXT NOT NULL, PRIMARY KEY(event_key,tree_id));
CREATE TABLE IF NOT EXISTS timer (
 id INTEGER PRIMARY KEY CHECK(id=1), revision INTEGER NOT NULL DEFAULT 0, mode TEXT NOT NULL DEFAULT '', started INTEGER NOT NULL DEFAULT 0,
 due INTEGER NOT NULL DEFAULT 0, duration INTEGER NOT NULL DEFAULT 0, left_ms INTEGER NOT NULL DEFAULT 0, wait_started INTEGER NOT NULL DEFAULT 0, wait_due INTEGER NOT NULL DEFAULT 0
);
INSERT INTO timer(id) VALUES(1) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS timer_segments (id INTEGER PRIMARY KEY, revision INTEGER NOT NULL, kind TEXT NOT NULL, started INTEGER NOT NULL, ended INTEGER NOT NULL, UNIQUE(revision,kind));
CREATE TABLE IF NOT EXISTS auto_break (
 id INTEGER PRIMARY KEY CHECK(id=1), enabled INTEGER NOT NULL DEFAULT 1, window_start INTEGER NOT NULL DEFAULT 0,
 last_activity INTEGER NOT NULL DEFAULT 0, snooze_until INTEGER NOT NULL DEFAULT 0, pending_since INTEGER NOT NULL DEFAULT 0, seq INTEGER NOT NULL DEFAULT 0
);
INSERT INTO auto_break(id) VALUES(1) ON CONFLICT DO NOTHING;`

func openDatabase(ctx context.Context, path string, usage UsageSource) (*sql.DB, error) {
	db, err := sqlitedb.Open(path)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*sql.DB, error) { return nil, errors.Join(err, db.Close()) }
	var tables, meta, trees, growth, islands int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(name='forest_meta'),0),COALESCE(SUM(name='trees'),0),COALESCE(SUM(name='growth'),0),COALESCE(SUM(name='islands'),0) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&tables, &meta, &trees, &growth, &islands); err != nil {
		return fail(err)
	}
	version := 0
	if meta > 0 {
		if err := db.QueryRowContext(ctx, `SELECT schema FROM forest_meta WHERE id=1`).Scan(&version); err != nil {
			return fail(fmt.Errorf("读取森林版本: %w", err))
		}
	}
	if version > 2 {
		return fail(fmt.Errorf("不支持的森林版本 %d", version))
	}
	if tables > 0 && meta == 0 && (trees == 0 || (growth == 0 && islands == 0)) {
		return fail(fmt.Errorf("目标文件不是可识别的森林数据库"))
	}
	rebuild := tables > 0 && version < 2
	if !rebuild && tables > 0 {
		if err := upgradeForest(ctx, db); err != nil {
			return fail(fmt.Errorf("升级个人森林结构: %w", err))
		}
		return db, nil
	}
	// 先查询账本边界，查询失败时绝不删除原森林。
	cursor, until, err := usage.GrowthReplayBoundary(ctx)
	if err != nil {
		return fail(fmt.Errorf("读取森林重放边界: %w", err))
	}
	if rebuild {
		if err := db.Close(); err != nil {
			return nil, err
		}
		for _, file := range []string{path + "-wal", path + "-shm", path} {
			if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("删除旧森林 %s: %w", file, err)
			}
		}
		db, err = sqlitedb.Open(path)
		if err != nil {
			return nil, err
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer sqlitedb.Rollback(tx, "Forest")
	txFail := func(err error) (*sql.DB, error) { return fail(errors.Join(err, tx.Rollback())) }
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return txFail(fmt.Errorf("初始化个人森林: %w", err))
	}
	if err := migrateLayout(ctx, tx); err != nil {
		return txFail(fmt.Errorf("初始化森林布局: %w", err))
	}
	if _, err := tx.ExecContext(ctx, `UPDATE forest_meta SET replay_until=?,replay_cursor=? WHERE id=1`, until, cursor); err != nil {
		return txFail(err)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE forest_activity SET checked_usage=? WHERE id=1`, until); err != nil {
		return txFail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	if rebuild {
		log.Printf("[Forest-Migrate] 检测到旧版森林数据，已删除并按用量账本重建")
	}
	return db, nil
}

func upgradeForest(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Forest")
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return err
	}
	if err := migrateLayout(ctx, tx); err != nil {
		return err
	}
	return tx.Commit()
}

func bumpRevision(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `UPDATE forest_meta SET revision=revision+1 WHERE id=1`)
	return err
}
