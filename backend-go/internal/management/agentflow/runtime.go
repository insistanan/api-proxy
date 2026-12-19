package agentflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// OpenLocal 统一网关与不同安装位置的 Skill 的运行目录。旧库只在首次升级时导入，不删除原件。
func OpenLocal(ctx context.Context, legacy string) (*Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(home, ".api-proxy", "agent-flow")
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	s, err := Open(ctx, filepath.Join(root, "runtime.db"))
	if err != nil {
		return nil, err
	}
	if err := s.importLegacy(ctx, legacy); err != nil {
		return nil, errors.Join(err, s.Close())
	}
	return s, nil
}

func initializeRuntime(ctx context.Context, db *sql.DB) error {
	return sqlitedb.WithWriteTx(ctx, db, "AgentFlow", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			CREATE TABLE IF NOT EXISTS flow_runtime(version INTEGER PRIMARY KEY, imported INTEGER NOT NULL);
			INSERT INTO flow_runtime SELECT 2, 0 WHERE NOT EXISTS (SELECT 1 FROM flow_runtime);
			CREATE TABLE IF NOT EXISTS flow_deleted_requests(
			    kind TEXT NOT NULL, id TEXT NOT NULL, PRIMARY KEY(kind,id)
			);
			CREATE TRIGGER IF NOT EXISTS remember_flow_delete AFTER DELETE ON agent_flows
			BEGIN
			    INSERT INTO flow_deleted_requests(kind,id) VALUES('flow',OLD.id);
			END;
			CREATE TRIGGER IF NOT EXISTS remember_run_delete AFTER DELETE ON agent_flow_runs WHEN OLD.source='web'
			BEGIN
			    INSERT INTO flow_deleted_requests(kind,id) VALUES('run',OLD.id);
			END;
			CREATE TABLE IF NOT EXISTS flow_jobs(
			    run_id TEXT PRIMARY KEY REFERENCES agent_flow_runs(id) ON DELETE CASCADE,
			    state TEXT NOT NULL, wake_at INTEGER NOT NULL DEFAULT 0
			);
			CREATE INDEX IF NOT EXISTS flow_wake ON flow_jobs(wake_at) WHERE wake_at>0;
			CREATE TABLE IF NOT EXISTS flow_turns(
			    id TEXT PRIMARY KEY, run_id TEXT NOT NULL REFERENCES flow_jobs(run_id) ON DELETE CASCADE,
			    node_id TEXT NOT NULL, session_id TEXT NOT NULL, message_id TEXT NOT NULL,
			    phase TEXT NOT NULL, intent TEXT NOT NULL DEFAULT '', report TEXT NOT NULL DEFAULT '',
			    detail TEXT NOT NULL DEFAULT '', progress TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
			    dirty INTEGER NOT NULL DEFAULT 0
			);
			CREATE TABLE IF NOT EXISTS flow_turn_boundaries(
			    turn_id TEXT PRIMARY KEY REFERENCES flow_turns(id) ON DELETE CASCADE,
			    previous_idle TEXT NOT NULL, end_idle TEXT NOT NULL DEFAULT '',
			    recall_requested INTEGER NOT NULL DEFAULT 0, delivery_confirmed INTEGER NOT NULL DEFAULT 0
			);
			CREATE TABLE IF NOT EXISTS flow_control_attempts(
			    turn_id TEXT PRIMARY KEY REFERENCES flow_turns(id) ON DELETE CASCADE,
			    revision INTEGER NOT NULL
			);
			CREATE INDEX IF NOT EXISTS flow_by_run ON flow_turns(run_id);
			CREATE INDEX IF NOT EXISTS flow_by_message ON flow_turns(session_id,message_id);
			CREATE INDEX IF NOT EXISTS flow_dirty ON flow_turns(dirty) WHERE dirty=1;
			CREATE UNIQUE INDEX IF NOT EXISTS flow_live_session ON flow_turns(session_id)
			    WHERE session_id<>'' AND phase IN ('reserved','starting','sending','running','unknown');
			CREATE TABLE IF NOT EXISTS flow_joins(
			    id TEXT PRIMARY KEY, payload TEXT NOT NULL, expires INTEGER NOT NULL, error TEXT NOT NULL DEFAULT ''
			);
		`)
		if err != nil {
			return err
		}
		var version int
		if err := tx.QueryRowContext(ctx, "SELECT version FROM flow_runtime").Scan(&version); err != nil {
			return err
		}
		if version != 2 {
			return fmt.Errorf("不支持的智能体编排协议版本 %d", version)
		}
		if _, err := sqlitedb.EnsureColumn(ctx, tx, "flow_turn_boundaries", "end_idle", "TEXT NOT NULL DEFAULT ''"); err != nil {
			return err
		}
		if _, err := sqlitedb.EnsureColumn(ctx, tx, "flow_turn_boundaries", "recall_requested", "INTEGER NOT NULL DEFAULT 0"); err != nil {
			return err
		}
		_, err = sqlitedb.EnsureColumn(ctx, tx, "flow_turn_boundaries", "delivery_confirmed", "INTEGER NOT NULL DEFAULT 0")
		return err
	})
}

func (s *Store) importLegacy(ctx context.Context, path string) (err error) {
	var imported bool
	if err := s.db.QueryRowContext(ctx, "SELECT imported FROM flow_runtime").Scan(&imported); err != nil || imported {
		return err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		_, err = s.db.ExecContext(ctx, "UPDATE flow_runtime SET imported=1")
		return err
	} else if err != nil {
		return err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ? AS legacy", path); err != nil {
		return err
	}
	defer func() {
		_, detachErr := conn.ExecContext(context.Background(), "DETACH DATABASE legacy")
		err = errors.Join(err, detachErr)
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "AgentFlow")
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO agent_flows SELECT * FROM legacy.agent_flows;
		INSERT INTO agent_flow_runs SELECT * FROM legacy.agent_flow_runs;
		INSERT INTO agent_flow_events SELECT * FROM legacy.agent_flow_events;
		UPDATE flow_runtime SET imported=1;
	`); err != nil {
		return fmt.Errorf("导入旧编排记录失败: %w", err)
	}
	return tx.Commit()
}
