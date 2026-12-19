package agentflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type operation struct {
	action  string
	client  string
	request TurnRequest
}

type update struct {
	Run
	events     []RunEvent
	operations []operation
	now        int64
}

type scheduler struct {
	ctx     context.Context
	ready   atomic.Bool
	mu      sync.Mutex
	workers sync.WaitGroup
}

func (q *scheduler) available() error {
	if q == nil || !q.ready.Load() || q.ctx.Err() != nil {
		return fmt.Errorf("%w: 编排调度尚未就绪，请稍后重试", ErrConflict)
	}
	return nil
}

// StartScheduler 统一唤醒到期任务和发生变更的轮次，不逐个轮询客户端。
func (s *Store) StartScheduler(resolve DriverResolver) func() error {
	s.resolve = resolve
	ctx, stop := context.WithCancel(context.Background())
	q := &scheduler{ctx: ctx}
	s.scheduler = q
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			if err := s.tick(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Printf("[AgentFlow-Scheduler] 调度失败: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() error {
		q.mu.Lock()
		stop()
		q.mu.Unlock()
		<-done
		q.workers.Wait()
		return nil
	}
}

// 负值只表示旧运行尚未对账。对账与清除此标记在同一事务，失败只重试该运行。
const recoveryWake = -1

func (s *Store) tick(ctx context.Context) error {
	if !s.scheduler.ready.Load() {
		if _, err := s.db.ExecContext(ctx, `UPDATE flow_jobs SET wake_at=? WHERE run_id IN
			(SELECT id FROM agent_flow_runs WHERE completed_at=0)`, recoveryWake); err != nil {
			return err
		}
		s.scheduler.ready.Store(true)
	}
	ids, err := sqlitedb.QueryValues(ctx, s.db, func(row sqlitedb.Scanner) (string, error) {
		var id string
		err := row.Scan(&id)
		return id, err
	}, `SELECT run_id FROM flow_jobs WHERE wake_at>0 AND wake_at<=? OR wake_at=?
		UNION SELECT run_id FROM flow_turns WHERE dirty=1`, time.Now().UnixMilli(), recoveryWake)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := s.advance(ctx, id, nil); err != nil && !errors.Is(err, ErrNotFound) && !errors.Is(err, ErrConflict) {
			log.Printf("[AgentFlow-Advance] 推进运行失败: %v", err)
		}
	}
	return s.acceptJoins(ctx)
}

func loadExecution(ctx context.Context, tx *sql.Tx, id string) (*Execution, error) {
	var state string
	if err := tx.QueryRowContext(ctx, "SELECT state FROM flow_jobs WHERE run_id=?", id).Scan(&state); err != nil {
		return nil, err
	}
	var execution Execution
	if err := json.Unmarshal([]byte(state), &execution); err != nil {
		return nil, err
	}
	return &execution, nil
}

func (s *Store) advance(ctx context.Context, id string, command *Control) (Run, error) {
	var u update
	err := sqlitedb.WithWriteTx(ctx, s.db, "AgentFlow", func(tx *sql.Tx) error {
		// 先取得写事务，再读状态，防止控制、Skill 交付与调度并发派发同一任务。
		var previousWake int64
		if err := tx.QueryRowContext(ctx, "UPDATE flow_jobs SET wake_at=wake_at WHERE run_id=? RETURNING wake_at", id).Scan(&previousWake); err != nil {
			return err
		}
		recovering := previousWake == recoveryWake
		if recovering && command != nil {
			return fmt.Errorf("%w: 正在核对原生会话，请稍后再操作", ErrConflict)
		}
		run, err := scanRun(tx.QueryRowContext(ctx, `SELECT id,flow_id,title,source,status,client,model,thinking_level,
			workspace,prompt,session_id,summary,graph,event_count,created_at,updated_at,completed_at FROM agent_flow_runs WHERE id=?`, id))
		if err != nil {
			return err
		}
		if run.CompletedAt != 0 {
			return ErrConflict
		}
		run.Execution, err = loadExecution(ctx, tx, id)
		if err != nil {
			return err
		}
		u.Run, u.now = run, max(time.Now().UnixMilli(), run.UpdatedAt+1)
		if recovering && u.Execution.Control == "" {
			u.Execution.Control = "hold"
			for i := range u.Execution.Steps {
				step := &u.Execution.Steps[i]
				if step.Status == "retrying" {
					step.Status, step.RetryAt = "interrupted", 0
				}
			}
		}
		if command != nil && command.Revision != run.UpdatedAt {
			return ErrConflict
		}
		if command != nil && command.Action == "check" {
			// 核对不消费待处理的信号，也不提前触发到期重试或下游派发。
			u.now = run.UpdatedAt
			return u.control(ctx, tx, *command)
		}
		if err := u.sync(ctx, tx, recovering); err != nil {
			return err
		}
		if command != nil {
			if err := u.control(ctx, tx, *command); err != nil {
				return err
			}
		}
		wake, err := u.schedule(ctx, tx, s.assets)
		if err != nil {
			return err
		}
		return u.save(ctx, tx, wake)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	for _, op := range u.operations {
		op.request.Revision = u.now
		s.dispatch(op)
	}
	if command != nil && command.Action == "check" {
		return u.Run, nil
	}
	s.broker.publishCatalog(StreamMessage{Kind: "run_upsert", Run: &u.Run})
	if len(u.events) == 0 {
		s.broker.publishRun(id, StreamMessage{Kind: "state", Run: &u.Run})
	}
	for i := range u.events {
		s.broker.publishRun(id, StreamMessage{Kind: "event", Run: &u.Run, Event: &u.events[i]})
	}
	return u.Run, nil
}

func (u *update) save(ctx context.Context, tx *sql.Tx, wake int64) error {
	u.aggregate()
	state, err := json.Marshal(u.Execution)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE flow_jobs SET state=?,wake_at=? WHERE run_id=?", string(state), wake, u.ID); err != nil {
		return err
	}
	u.UpdatedAt = u.now
	u.EventCount += len(u.events)
	_, err = tx.ExecContext(ctx, `UPDATE agent_flow_runs SET status=?,session_id=?,summary=?,event_count=?,updated_at=?,completed_at=?,model=?,thinking_level=? WHERE id=?`,
		u.Status, u.SessionID, u.Summary, u.EventCount, u.UpdatedAt, u.CompletedAt, u.Model, u.ThinkingLevel, u.ID)
	return err
}

func (s *Store) dispatch(op operation) {
	q := s.scheduler
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.ctx.Err() != nil {
		return
	}
	q.workers.Add(1)
	go func() {
		defer q.workers.Done()
		ctx := q.ctx
		d, err := s.resolve(ctx, op.client)
		if err == nil {
			switch op.action {
			case "start":
				err = d.Start(ctx, op.request)
			case "resume":
				err = d.Resume(ctx, op.request)
			case "observe":
				err = d.Observe(ctx, op.request)
			case "interrupt":
				err = d.Cancel(ctx, op.request)
			default:
				err = fmt.Errorf("未知调度操作: %s", op.action)
			}
		}
		if err == nil || ctx.Err() != nil {
			return
		}
		log.Printf("[AgentFlow-Driver] 执行操作失败: %v", err)
		// 核对准备阶段失败时只更新原因；无法启动观察者不代表原派发者已交还会话。
		isDispatch := op.action == "start" || op.action == "resume"
		_, writeErr := s.db.ExecContext(ctx, `UPDATE flow_turns SET phase=CASE
			WHEN phase='starting' AND NOT ? THEN phase WHEN phase IN ('reserved','starting') THEN 'unsent' ELSE 'unknown' END,
			reason=?, dirty=1 WHERE id=? AND (phase IN ('running','unknown') OR (phase='sending' AND NOT ?) OR
			(phase IN ('reserved','starting') AND ?) OR (phase='starting' AND intent<>'' AND ?)) AND NOT EXISTS
			(SELECT 1 FROM flow_control_attempts WHERE turn_id=flow_turns.id AND revision>?)`,
			isDispatch, err.Error(), op.request.ID, op.request.InspectOnly, isDispatch, op.action == "observe", op.request.Revision)
		if writeErr != nil {
			log.Printf("[AgentFlow-Driver] 保存操作失败状态失败: %v", writeErr)
		}
	}()
}
