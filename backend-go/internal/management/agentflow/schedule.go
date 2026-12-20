package agentflow

import (
	"context"
	"database/sql"
	"fmt"
)

// 未领取的预留可以撤销。若创建或发送已开始，超时和重启都只允许对账。
func (u *update) expire(ctx context.Context, tx *sql.Tx, t *turnRecord) error {
	switch t.Phase {
	case TurnReserved:
		t.Phase, t.Reason = TurnUnsent, "派发准备已取消，输入未发送"
	case TurnPreparing:
		if t.NativeSession == "" {
			t.Phase, t.Reason = TurnUnknown, "创建会话结果未知，请核对原生客户端"
		} else {
			t.Phase, t.Reason = TurnUnsent, "会话已创建，输入尚未发送"
		}
	case TurnSending:
		t.Phase, t.Reason = TurnUnknown, "发送结果未知，正在核对原消息"
	}
	t.ObserveAt = 0
	return u.record(ctx, tx, t)
}

func (u *update) recover(ctx context.Context, tx *sql.Tx) error {
	if u.Execution.Control == "" {
		u.Execution.Control = "hold"
	} else {
		// 保留已有暂停或停止意图，但禁止用重启前的修订解除它。
		u.Execution.ControlRevision++
	}
	for i := range u.Execution.Steps {
		step := &u.Execution.Steps[i]
		// 重启前的组暂停不再授权批量恢复旧轮次。
		step.GroupPaused = false
		if step.Status == "retrying" {
			step.Status, step.RetryAt, step.Reason = "interrupted", 0, "网关重启，已暂停自动继续"
		}
	}
	turns, err := loadActiveTurns(ctx, tx, u.ID)
	if err != nil {
		return err
	}
	for _, t := range turns {
		step, err := u.target(t)
		if err != nil {
			return err
		}
		// 原控制可能已经执行，也可能尚未发出。两种情况都不能恢复中断授权。
		if t.Intent != "" {
			step.IntentRevision = 0
		}
		switch t.Phase {
		case TurnReserved, TurnPreparing, TurnSending:
			if err := u.expire(ctx, tx, t); err != nil {
				return err
			}
		case TurnQueued, TurnDelivered, TurnUnknown, TurnUnsent:
			t.ObserveAt = u.now
			if t.NativeSession == "" {
				t.ObserveAt = 0
			}
			if err := u.record(ctx, tx, t); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: 无法识别在途轮次状态", ErrInvalid)
		}
	}
	return nil
}

func (u *update) schedule(ctx context.Context, tx *sql.Tx) (int64, bool, error) {
	turns, err := loadActiveTurns(ctx, tx, u.ID)
	if err != nil {
		return 0, false, err
	}
	var changed bool
	for _, t := range turns {
		step, err := u.target(t)
		if err != nil {
			return 0, false, err
		}
		if t.Phase == TurnReserved || t.Phase == TurnPreparing || t.Phase == TurnSending {
			if t.ObserveAt > u.now {
				continue
			}
			if err := u.expire(ctx, tx, t); err != nil {
				return 0, false, err
			}
			changed = true
		}
		if t.NativeSession == "" || (t.Phase == TurnUnsent && !step.ModelCheck) {
			continue
		}
		if t.Intent != "" && step.IntentRevision > 0 && (t.Phase == TurnQueued || t.Phase == TurnDelivered) {
			if err := u.requestInterrupt(ctx, tx, t, step); err != nil {
				return 0, false, err
			}
		}
		if t.ObserveAt <= u.now {
			if err := u.requestObservation(ctx, tx, t, step, false); err != nil {
				return 0, false, err
			}
		}
	}
	if u.Execution.Control != "" || u.store.scheduler.ctx.Err() != nil {
		return 0, changed, nil
	}
	var wake int64
	for i := range u.Execution.Steps {
		step := &u.Execution.Steps[i]
		if step.InFlight || (step.Status != "pending" && step.Status != "retrying") {
			continue
		}
		if step.Status == "retrying" {
			if step.RetryAt > u.now {
				if wake == 0 || step.RetryAt < wake {
					wake = step.RetryAt
				}
				continue
			}
			t, err := loadTurnTx(ctx, tx, step.Turn)
			if err != nil {
				return 0, false, err
			}
			if !u.canRetry(step, t) {
				step.Status, step.RetryAt, step.Reason = "interrupted", 0, "自动继续条件已变化，请核对后继续"
				changed = true
				continue
			}
		}
		if !u.taskReady(i) {
			changed = changed || step.Status == "blocked"
			continue
		}
		if err := u.reserveTurn(ctx, tx, step); err != nil {
			return 0, false, err
		}
		changed = true
	}
	return wake, changed, nil
}

func (u *update) requestObservation(ctx context.Context, tx *sql.Tx, t *turnRecord, step *Step, inspect bool) error {
	if t.NativeSession == "" || t.Ended || (t.Phase != TurnQueued && t.Phase != TurnDelivered && t.Phase != TurnUnknown && !step.ModelCheck) {
		return fmt.Errorf("%w: 当前没有可核对的原生输入", ErrConflict)
	}
	boundary, err := loadBoundaryTx(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	t.ObserveAt = max(t.ObserveAt+1, u.now+observeLease.Milliseconds())
	t.UpdatedAt = u.now
	if err := saveTurnTx(ctx, tx, t); err != nil {
		return err
	}
	u.operations = append(u.operations, operation{
		action: "observe", runID: u.ID, turnID: t.ID, lease: t.ObserveAt,
		observe: &ObserveRequest{TurnID: t.ID, RunID: u.ID, Client: t.Client, Workspace: step.Workspace,
			SessionID: t.NativeSession, MessageID: t.MessageID, PreviousIdle: boundary.PreviousIdle,
			Delivered: t.Delivered, InspectOnly: inspect, ConfigOnly: step.ModelCheck},
	})
	return nil
}

func (u *update) requestInterrupt(ctx context.Context, tx *sql.Tx, t *turnRecord, step *Step) error {
	attempt, err := loadAttemptTx(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	if attempt != nil && attempt.Revision >= step.IntentRevision {
		return nil
	}
	boundary, err := loadBoundaryTx(ctx, tx, t.ID)
	if err != nil {
		return err
	}
	if err := upsertAttemptTx(ctx, tx, controlAttempt{TurnID: t.ID, Revision: step.IntentRevision,
		Action: t.Intent, Status: "requested", CreatedAt: u.now, UpdatedAt: u.now}); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE flow_turn_boundaries SET recall_requested=1 WHERE turn_id=?`, t.ID); err != nil {
		return err
	}
	u.operations = append(u.operations, operation{
		action: "interrupt", runID: u.ID, turnID: t.ID,
		interrupt: &InterruptRequest{TurnID: t.ID, RunID: u.ID, Client: t.Client, Workspace: step.Workspace,
			SessionID: t.NativeSession, MessageID: t.MessageID, PreviousIdle: boundary.PreviousIdle,
			Action: t.Intent, Revision: step.IntentRevision},
	})
	return nil
}
