package agentflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// Store 持久化智能体编排画布定义、并发运行记录与标准事件流，并向管理台广播实时变更。
type Store struct {
	db             *sql.DB
	broker         *broker
	resolve        DriverResolver
	gate           SkillGate
	historyEnabled func() bool
	scheduler      *scheduler
	assets         string
}

// Open 打开或初始化智能体编排 SQLite 数据库。
func Open(ctx context.Context, path string) (*Store, error) {
	if err := preflightFile(ctx, path); err != nil {
		return nil, fmt.Errorf("智能体编排运行库预检失败，%w", err)
	}
	return sqlitedb.OpenInitialized(path, func(db *sql.DB) (*Store, error) {
		if err := initialize(ctx, db); err != nil {
			return nil, err
		}
		return &Store{db: db, broker: newBroker(), assets: filepath.Join(filepath.Dir(path), "attachments")}, nil
	})
}

func initialize(ctx context.Context, db *sql.DB) error {
	return sqlitedb.InitializeV1(ctx, db, "AgentFlow", "智能体编排", func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			CREATE TABLE agent_flows (
				id TEXT PRIMARY KEY,
				graph TEXT NOT NULL,
				created_at INTEGER NOT NULL,
				updated_at INTEGER NOT NULL
			);
			CREATE TABLE agent_flow_runs (
				id TEXT PRIMARY KEY,
				flow_id TEXT NOT NULL,
				title TEXT NOT NULL,
				source TEXT NOT NULL,
				status TEXT NOT NULL,
				client TEXT NOT NULL,
				model TEXT NOT NULL,
				thinking_level TEXT NOT NULL,
				workspace TEXT NOT NULL,
				prompt TEXT NOT NULL,
				session_id TEXT NOT NULL,
				summary TEXT NOT NULL,
				graph TEXT NOT NULL,
				event_count INTEGER NOT NULL DEFAULT 0,
				created_at INTEGER NOT NULL,
				updated_at INTEGER NOT NULL,
				completed_at INTEGER NOT NULL DEFAULT 0
			);
			CREATE INDEX agent_flow_runs_order ON agent_flow_runs(updated_at DESC, id);
			CREATE TABLE agent_flow_events (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				run_id TEXT NOT NULL,
				node_id TEXT NOT NULL,
				type TEXT NOT NULL,
				channel TEXT NOT NULL,
				text TEXT NOT NULL,
				tool_name TEXT NOT NULL,
				tool_target TEXT NOT NULL,
				session_id TEXT NOT NULL,
				decision TEXT NOT NULL,
				usage TEXT NOT NULL,
				created_at INTEGER NOT NULL
			);
			CREATE INDEX agent_flow_events_run ON agent_flow_events(run_id, id);
		`)
		if err != nil {
			return err
		}
		return createRuntime(ctx, tx)
	})
}

// Close 停止所有 SSE 订阅者并关闭底层数据库。
func (s *Store) Close() error {
	s.broker.close()
	return s.db.Close()
}

// SubscribeRun 订阅单个运行实例的实时事件流。
func (s *Store) SubscribeRun(runID string) (<-chan RunMessage, func()) {
	return s.broker.runs.subscribe(runID)
}

// SubscribeCatalog 订阅运行列表的新增、更新与删除通知。
func (s *Store) SubscribeCatalog() (<-chan CatalogMessage, func()) {
	return s.broker.catalog.subscribe("")
}

// ListFlows 按更新时间倒序返回全部编排定义。
func (s *Store) ListFlows(ctx context.Context) ([]Flow, error) {
	return sqlitedb.QueryValues(ctx, s.db, scanFlow,
		"SELECT id, graph, created_at, updated_at FROM agent_flows ORDER BY updated_at DESC, id")
}

// SaveFlow 新建或按修订号更新一份编排定义。
func (s *Store) SaveFlow(ctx context.Context, id string, revision int64, input FlowInput) (Flow, error) {
	return s.writeFlow(ctx, id, revision, input, id == "")
}

// CreateFlow 允许管理台用同一请求编号核对断线前的新增结果。
func (s *Store) CreateFlow(ctx context.Context, requestID string, input FlowInput) (Flow, error) {
	if requestID != "" && (!nodeIDPattern.MatchString(requestID) || len(requestID) < 16) {
		return Flow{}, fmt.Errorf("%w: 新建请求编号无效", ErrInvalid)
	}
	return s.writeFlow(ctx, requestID, 0, input, true)
}

func (s *Store) writeFlow(ctx context.Context, id string, revision int64, input FlowInput, create bool) (Flow, error) {
	if err := input.validate(); err != nil {
		return Flow{}, err
	}
	if err := s.checkImages(input); err != nil {
		return Flow{}, err
	}
	rawGraph, err := json.Marshal(input)
	if err != nil {
		return Flow{}, fmt.Errorf("编码编排画布失败: %w", err)
	}
	return sqlitedb.TxResult(ctx, s.db, nil, "AgentFlow", func(tx *sql.Tx) (Flow, error) {
		now := time.Now().UnixMilli()
		if create {
			if id == "" {
				id = rand.Text()
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO agent_flows (id, graph, created_at, updated_at)
				SELECT ?, ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM flow_deleted_requests WHERE kind='flow' AND id=?)
				ON CONFLICT(id) DO NOTHING`, id, string(rawGraph), now, now, id)
			if err != nil {
				return Flow{}, err
			}
			entry, err := scanFlow(tx.QueryRowContext(ctx, "SELECT id,graph,created_at,updated_at FROM agent_flows WHERE id=? AND graph=?", id, string(rawGraph)))
			if errors.Is(err, sql.ErrNoRows) {
				return Flow{}, ErrConflict
			}
			return entry, err
		}
		var createdAt, currentUpdated int64
		err := tx.QueryRowContext(ctx,
			"SELECT created_at, updated_at FROM agent_flows WHERE id = ?", id).Scan(&createdAt, &currentUpdated)
		if errors.Is(err, sql.ErrNoRows) {
			return Flow{}, ErrNotFound
		}
		if err != nil {
			return Flow{}, err
		}
		if currentUpdated != revision {
			return Flow{}, ErrConflict
		}
		nextUpdated := max(now, revision+1)
		entry := Flow{FlowInput: input, ID: id, CreatedAt: createdAt, UpdatedAt: nextUpdated}
		_, err = tx.ExecContext(ctx,
			"UPDATE agent_flows SET graph = ?, updated_at = ? WHERE id = ?",
			string(rawGraph), entry.UpdatedAt, id)
		return entry, err
	})
}

// DeleteFlow 按修订号删除一份编排定义。
func (s *Store) DeleteFlow(ctx context.Context, id string, revision int64) error {
	return sqlitedb.WithWriteTx(ctx, s.db, "AgentFlow", func(tx *sql.Tx) error {
		var current int64
		err := tx.QueryRowContext(ctx, "SELECT updated_at FROM agent_flows WHERE id = ?", id).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if current != revision {
			return ErrConflict
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM agent_flows WHERE id = ?", id)
		return err
	})
}

func (s *Store) createRun(ctx context.Context, input CreateRunInput, id string, plan *Execution, reg *registration) (RunDetail, error) {
	title := strings.TrimSpace(input.Title)
	if title == "" || utf8.RuneCountInString(title) > 200 || strings.ContainsAny(title, "\r\n\x00") {
		return RunDetail{}, fmt.Errorf("%w: 任务标题须为 1–200 个字符且不能包含换行或空字符", ErrInvalid)
	}
	if len(input.Prompt) > MaxContentBytes || strings.ContainsRune(input.Prompt, 0) {
		return RunDetail{}, fmt.Errorf("%w: 任务内容不能超过 64 KiB 或包含空字符", ErrInvalid)
	}
	source := strings.TrimSpace(input.Source)
	if source != RunSourceSkill && source != RunSourceWeb {
		return RunDetail{}, fmt.Errorf("%w: 运行来源无效", ErrInvalid)
	}
	client := strings.TrimSpace(input.Client)
	if client == "" {
		return RunDetail{}, fmt.Errorf("%w: 缺少智能体客户端标识", ErrInvalid)
	}
	thinking := strings.TrimSpace(input.ThinkingLevel)
	workspace := strings.TrimSpace(input.Workspace)
	if strings.ContainsAny(workspace, "\r\n\x00") {
		return RunDetail{}, fmt.Errorf("%w: 工作区路径无效", ErrInvalid)
	}
	sessionID := strings.TrimSpace(input.SessionID)
	if strings.ContainsAny(sessionID, "\r\n\x00") {
		return RunDetail{}, fmt.Errorf("%w: 会话标识无效", ErrInvalid)
	}

	if plan == nil || len(plan.Steps) == 0 || (source == RunSourceWeb) != (input.Graph != nil) || (source == RunSourceSkill) != (reg != nil) {
		return RunDetail{}, fmt.Errorf("%w: 运行来源与计划不符", ErrInvalid)
	}
	rawGraph, err := json.Marshal(input.Graph)
	if err != nil {
		return RunDetail{}, fmt.Errorf("编码运行画布失败: %w", err)
	}

	detail, err := sqlitedb.TxResult(ctx, s.db, nil, "AgentFlow", func(tx *sql.Tx) (RunDetail, error) {
		now := time.Now().UnixMilli()
		run := Run{
			ID:            id,
			Execution:     plan,
			FlowID:        strings.TrimSpace(input.FlowID),
			Title:         title,
			Source:        source,
			Status:        RunStatusRunning,
			Client:        client,
			Model:         strings.TrimSpace(input.Model),
			ThinkingLevel: thinking,
			Workspace:     workspace,
			Prompt:        input.Prompt,
			SessionID:     sessionID,
			Graph:         input.Graph,
			Revision:      1,
			TaskCount:     len(plan.Steps),
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if err := s.scheduler.available(); err != nil {
			return RunDetail{}, err
		}
		if sessionID != "" {
			run.EventCount = 1
		}
		result, err := tx.ExecContext(ctx, `
			INSERT INTO agent_flow_runs (
				id, flow_id, title, source, status, client, model, thinking_level,
				workspace, prompt, session_id, summary, graph, event_count,
				created_at, updated_at, completed_at
			) SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?, 0
			WHERE NOT EXISTS (SELECT 1 FROM flow_deleted_requests WHERE kind='run' AND id=?)
			ON CONFLICT(id) DO NOTHING`,
			run.ID, run.FlowID, run.Title, run.Source, run.Status, run.Client, run.Model, run.ThinkingLevel,
			run.Workspace, run.Prompt, run.SessionID, string(rawGraph), run.EventCount, now, now, run.ID)
		if err != nil {
			return RunDetail{}, err
		}
		if n, err := result.RowsAffected(); err != nil {
			return RunDetail{}, err
		} else if n == 0 {
			return RunDetail{}, ErrConflict
		}

		plan.refreshControls(nil, "", false)
		if err := insertPlan(ctx, tx, run, reg); err != nil {
			return RunDetail{}, err
		}
		events := make([]RunEvent, 0, run.EventCount)
		if sessionID != "" {
			ev, err := insertEventTx(ctx, tx, run.ID, AppendEventInput{
				NodeID:    plan.Steps[0].NodeID,
				Type:      EventSessionReady,
				SessionID: sessionID,
				Text:      fmt.Sprintf("已接入 %s 原生会话", client),
			}, now)
			if err != nil {
				return RunDetail{}, err
			}
			events = append(events, ev)
		}
		return RunDetail{Run: run, Events: events}, nil
	})
	if err != nil {
		return RunDetail{}, err
	}
	s.broker.upsert(detail.Run)
	s.scheduler.notify()
	return detail, nil
}

// GetRun 返回指定运行实例及按序排列的事件列表。
func (s *Store) GetRun(ctx context.Context, runID string) (RunDetail, error) {
	return sqlitedb.ReadSnapshot(ctx, s.db, "AgentFlow", RunDetail{}, func(tx *sql.Tx) (RunDetail, error) {
		return readDetail(ctx, tx, runID)
	})
}

func readDetail(ctx context.Context, tx *sql.Tx, runID string) (RunDetail, error) {
	run, err := loadRunTx(ctx, tx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		return RunDetail{}, ErrNotFound
	}
	if err != nil {
		return RunDetail{}, err
	}
	events, err := sqlitedb.QueryValues(ctx, tx, scanRunEvent, `
		SELECT id, run_id, node_id, type, channel, text, tool_name, tool_target,
		       session_id, decision, usage, created_at
		FROM agent_flow_events
		WHERE run_id = ?
		ORDER BY id ASC`, runID)
	if err != nil {
		return RunDetail{}, err
	}
	run.Execution, err = loadExecution(ctx, tx, runID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return RunDetail{}, err
	}
	return RunDetail{Run: run, Events: events}, nil
}

// DeleteRun 删除指定已结束的受管运行实例及其事件历史。
func (s *Store) DeleteRun(ctx context.Context, runID string) error {
	return s.deleteRun(ctx, runID, false)
}

// DeleteRunForce 强制清理指定运行记录及其事件历史（不删除原生会话）。
func (s *Store) DeleteRunForce(ctx context.Context, runID string) error {
	return s.deleteRun(ctx, runID, true)
}

func (s *Store) deleteRun(ctx context.Context, runID string, force bool) error {
	err := sqlitedb.WithWriteTx(ctx, s.db, "AgentFlow", func(tx *sql.Tx) error {
		var managed, active bool
		err := tx.QueryRowContext(ctx, `SELECT j.run_id IS NOT NULL,r.completed_at=0 FROM agent_flow_runs r
			LEFT JOIN flow_jobs j ON j.run_id=r.id WHERE r.id=?`, runID).Scan(&managed, &active)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if !force {
			if !managed {
				return fmt.Errorf("%w: 历史归档仅供查看", ErrInvalid)
			}
			if active {
				return fmt.Errorf("%w: 请先停止运行并确认结果，再删除记录", ErrInvalid)
			}
		}
		res, err := tx.ExecContext(ctx, "DELETE FROM agent_flow_runs WHERE id = ?", runID)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM agent_flow_events WHERE run_id = ?", runID)
		return err
	})
	if err != nil {
		return err
	}
	s.broker.catalog.publish("", CatalogMessage{Kind: "run_deleted", RunID: runID})
	s.broker.runs.publish(runID, RunMessage{Kind: "run_deleted", RunID: runID})
	return nil
}

func insertEventTx(ctx context.Context, tx *sql.Tx, runID string, input AppendEventInput, now int64) (RunEvent, error) {
	decisionJSON := ""
	if input.Decision != nil {
		raw, err := json.Marshal(input.Decision)
		if err != nil {
			return RunEvent{}, fmt.Errorf("编码决策请求失败: %w", err)
		}
		decisionJSON = string(raw)
	}
	usageJSON := ""
	if input.Usage != nil {
		raw, err := json.Marshal(input.Usage)
		if err != nil {
			return RunEvent{}, fmt.Errorf("编码用量信息失败: %w", err)
		}
		usageJSON = string(raw)
	}
	res, err := tx.ExecContext(ctx, `
		INSERT INTO agent_flow_events (
			run_id, node_id, type, channel, text, tool_name, tool_target,
			session_id, decision, usage, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		runID, strings.TrimSpace(input.NodeID), input.Type, strings.TrimSpace(input.Channel),
		input.Text, strings.TrimSpace(input.ToolName), strings.TrimSpace(input.ToolTarget),
		strings.TrimSpace(input.SessionID), decisionJSON, usageJSON, now)
	if err != nil {
		return RunEvent{}, err
	}
	eventID, err := res.LastInsertId()
	if err != nil {
		return RunEvent{}, err
	}
	return RunEvent{
		ID:         eventID,
		RunID:      runID,
		NodeID:     strings.TrimSpace(input.NodeID),
		Type:       input.Type,
		Channel:    strings.TrimSpace(input.Channel),
		Text:       input.Text,
		ToolName:   strings.TrimSpace(input.ToolName),
		ToolTarget: strings.TrimSpace(input.ToolTarget),
		SessionID:  strings.TrimSpace(input.SessionID),
		Decision:   input.Decision,
		Usage:      input.Usage,
		CreatedAt:  now,
	}, nil
}

func scanFlow(row sqlitedb.Scanner) (Flow, error) {
	var flow Flow
	var rawGraph []byte
	if err := row.Scan(&flow.ID, &rawGraph, &flow.CreatedAt, &flow.UpdatedAt); err != nil {
		return Flow{}, err
	}
	if err := json.Unmarshal(rawGraph, &flow.FlowInput); err != nil {
		return Flow{}, fmt.Errorf("解析编排画布失败: %w", err)
	}
	return flow, nil
}

func scanRun(row sqlitedb.Scanner) (Run, error) {
	var run Run
	var rawGraph []byte
	err := row.Scan(&run.ID, &run.FlowID, &run.Title, &run.Source, &run.Status, &run.Client,
		&run.Model, &run.ThinkingLevel, &run.Workspace, &run.Prompt, &run.SessionID,
		&run.Summary, &rawGraph, &run.EventCount, &run.CreatedAt, &run.UpdatedAt, &run.CompletedAt,
		&run.Revision, &run.TaskCount, &run.DoneCount)
	if err != nil {
		return Run{}, err
	}
	if err := json.Unmarshal(rawGraph, &run.Graph); err != nil {
		return Run{}, fmt.Errorf("解析运行画布快照失败: %w", err)
	}
	return run, nil
}

func scanRunEvent(row sqlitedb.Scanner) (RunEvent, error) {
	var ev RunEvent
	var decisionJSON, usageJSON string
	err := row.Scan(
		&ev.ID, &ev.RunID, &ev.NodeID, &ev.Type, &ev.Channel, &ev.Text,
		&ev.ToolName, &ev.ToolTarget, &ev.SessionID, &decisionJSON, &usageJSON, &ev.CreatedAt,
	)
	if err != nil {
		return RunEvent{}, err
	}
	if decisionJSON != "" {
		var decision DecisionPayload
		if err := json.Unmarshal([]byte(decisionJSON), &decision); err != nil {
			return RunEvent{}, fmt.Errorf("解析决策事件失败: %w", err)
		}
		ev.Decision = &decision
	}
	if usageJSON != "" {
		var usage UsageInfo
		if err := json.Unmarshal([]byte(usageJSON), &usage); err != nil {
			return RunEvent{}, fmt.Errorf("解析用量事件失败: %w", err)
		}
		ev.Usage = &usage
	}
	return ev, nil
}
