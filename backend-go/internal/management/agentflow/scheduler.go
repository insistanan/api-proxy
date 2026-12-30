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
	action, runID, turnID string
	observe               *ObserveRequest
	interrupt             *InterruptRequest
	lease                 int64
}

type update struct {
	Run
	store      *Store
	events     []RunEvent
	operations []operation
	now        int64
	inspect    bool
}

type scheduler struct {
	ctx     context.Context
	ready   atomic.Bool
	wake    chan struct{}
	mu      sync.Mutex
	workers sync.WaitGroup
}

var errStaleTurn = errors.New("轮次状态已变化")

func (q *scheduler) available() error {
	if q == nil || !q.ready.Load() || q.ctx.Err() != nil {
		return fmt.Errorf("%w: 编排调度尚未就绪，请稍后重试", ErrConflict)
	}
	return nil
}

// 内存通知可以合并；到期任务与未处理的首次唤醒均已落库。
func (q *scheduler) notify() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// StartScheduler 在收到停机信号时立即停止准入和派发，不等 HTTP 长连接排空。
func (s *Store) StartScheduler(parent context.Context, resolve DriverResolver, gate SkillGate) func() error {
	ctx, stop := context.WithCancel(parent)
	q := &scheduler{ctx: ctx, wake: make(chan struct{}, 1)}
	s.resolve, s.gate, s.scheduler = resolve, gate, q
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(observePollInterval)
		defer ticker.Stop()
		for {
			if err := s.tick(ctx); err != nil && ctx.Err() == nil {
				log.Printf("[AgentFlow-Scheduler] 调度失败: %v", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-q.wake:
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

// 0 表示休眠，1 可用于立即唤醒。对账也用已到期的正值，让轮询只查 flow_wake 的索引范围。
// 启动时重标全部未结束运行，包括旧版留下的负值；对账失败仍能在下次 tick 重试。
const recoveryWake = 2

// ErrRecovering 表示网关尚未完成原生轮次对账，离线反馈必须保留到下一次消费。
var ErrRecovering = fmt.Errorf("%w: 正在核对原生会话，请稍后再操作", ErrConflict)

func (s *Store) tick(ctx context.Context) error {
	if !s.scheduler.ready.Load() {
		if _, err := s.db.ExecContext(ctx, `UPDATE flow_jobs SET wake_at=? WHERE run_id IN
			(SELECT id FROM agent_flow_runs WHERE completed_at=0)`, recoveryWake); err != nil {
			return err
		}
		s.scheduler.ready.Store(true)
	}
	now := time.Now().UnixMilli()
	ids, err := sqlitedb.QueryValues(ctx, s.db, func(row sqlitedb.Scanner) (string, error) {
		var id string
		err := row.Scan(&id)
		return id, err
	}, `SELECT run_id FROM flow_jobs WHERE wake_at>0 AND wake_at<=?
		UNION SELECT run_id FROM flow_turns WHERE observe_at>0 AND observe_at<=?`, now, now)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := s.mutateRun(ctx, id, nil); err != nil && !errors.Is(err, ErrNotFound) && ctx.Err() == nil {
			log.Printf("[AgentFlow-Advance] 推进运行失败: %v", err)
		}
	}
	return nil
}

func loadRunTx(ctx context.Context, tx *sql.Tx, id string) (Run, error) {
	return scanRun(tx.QueryRowContext(ctx, `SELECT id,flow_id,title,source,status,client,model,thinking_level,
		workspace,prompt,session_id,summary,graph,event_count,created_at,updated_at,completed_at,
		coalesce(j.revision,1),coalesce(j.task_count,0),coalesce(j.done_count,0)
		FROM agent_flow_runs r LEFT JOIN flow_jobs j ON j.run_id=r.id WHERE r.id=?`, id))
}

func loadExecution(ctx context.Context, tx *sql.Tx, id string) (*Execution, error) {
	var state []byte
	if err := tx.QueryRowContext(ctx, "SELECT state FROM flow_jobs WHERE run_id=?", id).Scan(&state); err != nil {
		return nil, err
	}
	var execution Execution
	if err := json.Unmarshal(state, &execution); err != nil {
		return nil, err
	}
	if err := execution.index(); err != nil {
		return nil, err
	}
	return &execution, nil
}

type mutation func(context.Context, *sql.Tx, *update) (bool, error)

// 同一笔提交只发布一条详情增量。观察续约、重复命令不改变视图修订。
func (s *Store) mutateRun(ctx context.Context, id string, change mutation) (Run, error) {
	var u update
	var baseline viewBaseline
	var publish bool
	err := sqlitedb.WithWriteTx(ctx, s.db, "AgentFlow", func(tx *sql.Tx) error {
		var wake int64
		if err := tx.QueryRowContext(ctx, "UPDATE flow_jobs SET wake_at=wake_at WHERE run_id=? RETURNING wake_at", id).Scan(&wake); err != nil {
			return err
		}
		if wake == recoveryWake && change != nil {
			return ErrRecovering
		}
		run, err := loadRunTx(ctx, tx, id)
		if err != nil {
			return err
		}
		run.Execution, err = loadExecution(ctx, tx, id)
		if err != nil {
			return err
		}
		u = update{Run: run, store: s, now: max(time.Now().UnixMilli(), run.UpdatedAt+1)}
		previous := run.Execution.Control
		baseline = captureView(run.Execution)
		if change != nil {
			changed, err := change(ctx, tx, &u)
			if err != nil || !changed {
				return err
			}
			if run.CompletedAt != 0 {
				return ErrConflict
			}
			publish = true
		} else if run.CompletedAt != 0 {
			return nil
		}
		if wake == recoveryWake {
			if err := u.recover(ctx, tx); err != nil {
				return err
			}
			publish = true
		}
		if u.inspect {
			wake = u.now
		} else {
			next, changed, err := u.schedule(ctx, tx)
			if err != nil {
				return err
			}
			wake, publish = next, publish || changed
		}
		if !publish {
			_, err := tx.ExecContext(ctx, "UPDATE flow_jobs SET wake_at=? WHERE run_id=?", wake, id)
			return err
		}
		u.aggregate()
		before := make(map[string]controlKey, len(baseline.steps))
		for i := range baseline.steps {
			before[baseline.steps[i].NodeID] = baseline.steps[i].controlKey()
		}
		u.DoneCount, u.TaskCount = 0, len(u.Execution.Steps)
		for _, step := range u.Execution.Steps {
			if step.Status == RunStatusCompleted {
				u.DoneCount++
			}
		}
		u.Execution.refreshControls(before, previous, u.CompletedAt != 0)
		return u.save(ctx, tx, wake)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Run{}, ErrNotFound
	}
	if err != nil {
		return Run{}, err
	}
	if publish {
		s.broker.upsert(u.Run)
		s.broker.runs.publish(id, u.delta(baseline))
		if u.inspect && u.CompletedAt == 0 {
			s.scheduler.notify()
		}
	}
	for _, op := range u.operations {
		s.dispatch(op)
	}
	return u.Run, nil
}

type turnChange func(*update, *turnRecord, *Step) (bool, error)

func (s *Store) mutateTurn(ctx context.Context, runID, turnID string, change turnChange) (Run, error) {
	return s.mutateRun(ctx, runID, func(ctx context.Context, tx *sql.Tx, u *update) (bool, error) {
		t, err := loadTurnTx(ctx, tx, turnID)
		if err != nil {
			return false, err
		}
		step, err := u.target(t)
		if err != nil {
			return false, err
		}
		changed, err := change(u, t, step)
		if err != nil || !changed {
			return false, err
		}
		return true, u.record(ctx, tx, t)
	})
}

func (u *update) save(ctx context.Context, tx *sql.Tx, wake int64) error {
	if u.CompletedAt != 0 {
		wake = 0
	}
	state, err := json.Marshal(u.Execution)
	if err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, `UPDATE flow_jobs SET state=?,wake_at=?,revision=revision+1,done_count=?,task_count=?
		WHERE run_id=? RETURNING revision`, string(state), wake, u.DoneCount, u.TaskCount, u.ID).Scan(&u.Revision); err != nil {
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
		var err error
		switch op.action {
		case "prepare":
			err = s.prepareTurn(q.ctx, op)
		case "observe":
			err = s.observeTurn(q.ctx, op)
		case "interrupt":
			err = s.interruptTurn(q.ctx, op)
		default:
			err = fmt.Errorf("未知调度操作: %s", op.action)
		}
		if err != nil && q.ctx.Err() == nil && !errors.Is(err, errStaleTurn) && !errors.Is(err, ErrNotFound) {
			log.Printf("[AgentFlow-Driver] %s 操作未结算: %v", op.action, err)
		}
	}()
}
