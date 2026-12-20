package agentflow

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
)

// RuntimeVersion 是新内核运行库格式版本。旧监督协议结构不能直接当作本版运行库使用。
const RuntimeVersion = 3

// OpenLocal 统一网关与不同安装位置的 Skill 的运行目录。
func OpenLocal(ctx context.Context) (*Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(home, ".api-proxy", "agent-flow")
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	return Open(ctx, filepath.Join(root, "runtime.db"))
}

func runtimeTableExists(ctx context.Context, tx *sql.Tx) (bool, error) {
	var exists bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='flow_runtime')`).Scan(&exists)
	return exists, err
}

// 仅创建全新结构，和基础表、user_version 同事务提交。已有运行库需先完成独立预检。
func createRuntime(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `
		CREATE TABLE flow_runtime(version INTEGER PRIMARY KEY);
		INSERT INTO flow_runtime(version) VALUES (?);
		CREATE TABLE flow_deleted_requests(
		    kind TEXT NOT NULL, id TEXT NOT NULL, PRIMARY KEY(kind,id)
		);
		CREATE TRIGGER remember_flow_delete AFTER DELETE ON agent_flows
		BEGIN
		    INSERT OR IGNORE INTO flow_deleted_requests(kind,id) VALUES('flow',OLD.id);
		END;
		CREATE TRIGGER remember_run_delete AFTER DELETE ON agent_flow_runs WHEN OLD.source IN ('web','skill')
		BEGIN
		    INSERT OR IGNORE INTO flow_deleted_requests(kind,id) VALUES('run',OLD.id);
		END;
		CREATE TABLE flow_jobs(
		    run_id TEXT PRIMARY KEY REFERENCES agent_flow_runs(id) ON DELETE CASCADE,
		    state TEXT NOT NULL, wake_at INTEGER NOT NULL DEFAULT 0,
		    revision INTEGER NOT NULL, task_count INTEGER NOT NULL, done_count INTEGER NOT NULL
		);
		CREATE INDEX flow_wake ON flow_jobs(wake_at) WHERE wake_at>0;
		CREATE TABLE flow_archived_inputs(
		    client TEXT NOT NULL, session_id TEXT NOT NULL, message_id TEXT NOT NULL,
		    PRIMARY KEY(client,session_id,message_id)
		);
		CREATE TABLE flow_registrations(
		    request_id TEXT PRIMARY KEY, run_id TEXT NOT NULL,
		    identity TEXT NOT NULL UNIQUE, digest TEXT NOT NULL,
		    turn_id TEXT NOT NULL UNIQUE, missing_images INTEGER NOT NULL
		);
		CREATE TABLE flow_turns(
		    id TEXT PRIMARY KEY,
		    run_id TEXT NOT NULL REFERENCES flow_jobs(run_id) ON DELETE CASCADE,
		    node_id TEXT NOT NULL,
		    session_key TEXT NOT NULL,
		    client TEXT NOT NULL,
		    scope TEXT NOT NULL DEFAULT '',
		    native_session TEXT NOT NULL DEFAULT '',
		    message_id TEXT NOT NULL DEFAULT '',
		    phase TEXT NOT NULL,
		    input_kind TEXT NOT NULL DEFAULT '',
		    input TEXT NOT NULL DEFAULT '',
		    model TEXT NOT NULL DEFAULT '',
		    thinking_level TEXT NOT NULL DEFAULT '',
		    images TEXT NOT NULL DEFAULT '[]',
		    delivered INTEGER NOT NULL DEFAULT 0,
		    ended INTEGER NOT NULL DEFAULT 0,
		    end_outcome TEXT NOT NULL DEFAULT '',
		    end_idle TEXT NOT NULL DEFAULT '',
		    failed INTEGER NOT NULL DEFAULT 0,
		    fail_reason TEXT NOT NULL DEFAULT '',
		    intent TEXT NOT NULL DEFAULT '',
		    delivery TEXT NOT NULL DEFAULT '',
		    reason TEXT NOT NULL DEFAULT '',
		    progress TEXT NOT NULL DEFAULT '',
		    decision TEXT NOT NULL DEFAULT '',
		    observe_at INTEGER NOT NULL DEFAULT 0,
		    created_at INTEGER NOT NULL,
		    updated_at INTEGER NOT NULL
		);
		CREATE INDEX flow_turns_by_run ON flow_turns(run_id, created_at);
		CREATE UNIQUE INDEX flow_turns_by_message ON flow_turns(client,scope,native_session,message_id);
		CREATE UNIQUE INDEX flow_turns_occupied_session
		    ON flow_turns(client,scope,native_session) WHERE `+occupiedSessionSQL+`;
		CREATE INDEX flow_turns_observe ON flow_turns(observe_at) WHERE observe_at>0;
		CREATE TABLE flow_turn_boundaries(
		    turn_id TEXT PRIMARY KEY REFERENCES flow_turns(id) ON DELETE CASCADE,
		    previous_idle TEXT NOT NULL DEFAULT '',
		    end_idle TEXT NOT NULL DEFAULT '',
		    recall_requested INTEGER NOT NULL DEFAULT 0,
		    delivery_confirmed INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE flow_control_attempts(
		    turn_id TEXT PRIMARY KEY REFERENCES flow_turns(id) ON DELETE CASCADE,
		    revision INTEGER NOT NULL DEFAULT 0,
		    action TEXT NOT NULL DEFAULT '',
		    status TEXT NOT NULL DEFAULT '',
		    reason TEXT NOT NULL DEFAULT '',
		    created_at INTEGER NOT NULL DEFAULT 0,
		    updated_at INTEGER NOT NULL DEFAULT 0
		);
		CREATE TABLE flow_commands(
		    run_id TEXT NOT NULL REFERENCES flow_jobs(run_id) ON DELETE CASCADE,
		    command_id TEXT NOT NULL, digest TEXT NOT NULL, accepted_at INTEGER NOT NULL,
		    PRIMARY KEY(run_id,command_id)
		);
		CREATE TABLE flow_feedback(
		    event_id TEXT PRIMARY KEY,
		    run_id TEXT NOT NULL REFERENCES flow_jobs(run_id) ON DELETE CASCADE,
		    turn_id TEXT NOT NULL REFERENCES flow_turns(id) ON DELETE CASCADE,
		    kind TEXT NOT NULL, digest TEXT NOT NULL,
		    created_at INTEGER NOT NULL
		);
		CREATE UNIQUE INDEX flow_terminal_feedback ON flow_feedback(turn_id) WHERE kind IN ('decision','finish','fail');
	`, RuntimeVersion)
	return err
}
