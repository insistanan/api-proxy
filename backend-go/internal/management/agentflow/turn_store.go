package agentflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// 只有明确未投递且不再核对配置，或原生轮次确已结束，才释放占用。
const occupiedSessionSQL = `native_session<>'' AND (phase IN ('reserved','preparing','sending','queued','delivered','unknown') OR (phase='unsent' AND observe_at>0))`

var errOccupied = fmt.Errorf("%w: 原生会话正在执行其他任务，请核对后再继续", ErrConflict)

const turnColumns = `id,run_id,node_id,session_key,client,scope,native_session,message_id,phase,input_kind,
	input,model,thinking_level,images,delivered,ended,end_outcome,end_idle,failed,fail_reason,
	intent,delivery,reason,progress,decision,observe_at,created_at,updated_at`

func scanTurn(row sqlitedb.Scanner) (*turnRecord, error) {
	var t turnRecord
	var rawImages []byte
	err := row.Scan(&t.ID, &t.RunID, &t.NodeID, &t.SessionKey, &t.Client, &t.Scope, &t.NativeSession, &t.MessageID, &t.Phase, &t.InputKind,
		&t.Input, &t.Model, &t.ThinkingLevel, &rawImages, &t.Delivered, &t.Ended, &t.EndOutcome, &t.EndIdle, &t.Failed, &t.FailReason,
		&t.Intent, &t.Delivery, &t.Reason, &t.Progress, &t.Decision, &t.ObserveAt, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(rawImages, &t.Images); err != nil {
		return nil, fmt.Errorf("解析轮次图片引用失败: %w", err)
	}
	return &t, nil
}

func loadTurnTx(ctx context.Context, tx *sql.Tx, id string) (*turnRecord, error) {
	turn, err := scanTurn(tx.QueryRowContext(ctx, "SELECT "+turnColumns+" FROM flow_turns WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return turn, err
}

func loadActiveTurns(ctx context.Context, tx *sql.Tx, runID string) ([]*turnRecord, error) {
	return sqlitedb.QueryValues(ctx, tx, scanTurn, `SELECT `+turnColumns+` FROM flow_turns WHERE run_id=?
		AND ended=0 AND (phase<>'unsent' OR observe_at>0) ORDER BY created_at,id`, runID)
}

func insertTurnTx(ctx context.Context, tx *sql.Tx, t *turnRecord, previousIdle string) error {
	images, err := json.Marshal(t.Images)
	if err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO flow_turns(`+turnColumns+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(client,scope,native_session) WHERE `+occupiedSessionSQL+` DO NOTHING`,
		t.ID, t.RunID, t.NodeID, t.SessionKey, t.Client, t.Scope, t.NativeSession, t.MessageID, t.Phase, t.InputKind,
		t.Input, t.Model, t.ThinkingLevel, string(images), t.Delivered, t.Ended, t.EndOutcome, t.EndIdle, t.Failed, t.FailReason,
		t.Intent, t.Delivery, t.Reason, t.Progress, t.Decision, t.ObserveAt, t.CreatedAt, t.UpdatedAt)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errOccupied
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO flow_turn_boundaries(turn_id,previous_idle,delivery_confirmed) VALUES (?,?,?)`, t.ID, previousIdle, t.Delivered)
	return err
}

// 消息身份与输入一经预留就不再改写。迟到回执不能撤销已提交的投递或结束证据。
func saveTurnTx(ctx context.Context, tx *sql.Tx, t *turnRecord) error {
	res, err := tx.ExecContext(ctx, `UPDATE flow_turns SET native_session=?,phase=?,delivered=?,ended=?,end_outcome=?,end_idle=?,
		failed=?,fail_reason=?,intent=?,delivery=?,reason=?,progress=?,decision=?,observe_at=?,updated_at=?,model=?,thinking_level=?
		WHERE id=? AND run_id=? AND message_id=? AND (native_session='' OR native_session=?) AND delivered<=? AND ended<=?`,
		t.NativeSession, t.Phase, t.Delivered, t.Ended, t.EndOutcome, t.EndIdle, t.Failed, t.FailReason, t.Intent, t.Delivery,
		t.Reason, t.Progress, t.Decision, t.ObserveAt, t.UpdatedAt, t.Model, t.ThinkingLevel, t.ID, t.RunID, t.MessageID, t.NativeSession, t.Delivered, t.Ended)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errStaleTurn
	}
	if t.Delivered || t.Ended {
		_, err = tx.ExecContext(ctx, `UPDATE flow_turn_boundaries SET delivery_confirmed=max(delivery_confirmed,?),end_idle=? WHERE turn_id=?`, t.Delivered, t.EndIdle, t.ID)
	}
	return err
}

func loadBoundaryTx(ctx context.Context, tx *sql.Tx, turnID string) (turnBoundary, error) {
	var b turnBoundary
	err := tx.QueryRowContext(ctx, `SELECT previous_idle,end_idle,recall_requested,delivery_confirmed FROM flow_turn_boundaries WHERE turn_id=?`, turnID).
		Scan(&b.PreviousIdle, &b.EndIdle, &b.RecallRequested, &b.DeliveryConfirmed)
	if errors.Is(err, sql.ErrNoRows) {
		return b, fmt.Errorf("%w: 缺少轮次边界，不能派发或中断", ErrInvalid)
	}
	return b, err
}

func loadAttemptTx(ctx context.Context, tx *sql.Tx, turnID string) (*controlAttempt, error) {
	var a controlAttempt
	err := tx.QueryRowContext(ctx, `SELECT turn_id,revision,action,status,reason,created_at,updated_at FROM flow_control_attempts WHERE turn_id=?`, turnID).
		Scan(&a.TurnID, &a.Revision, &a.Action, &a.Status, &a.Reason, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &a, err
}

func upsertAttemptTx(ctx context.Context, tx *sql.Tx, a controlAttempt) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO flow_control_attempts(turn_id,revision,action,status,reason,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?) ON CONFLICT(turn_id) DO UPDATE SET revision=excluded.revision,action=excluded.action,
		status=excluded.status,reason=excluded.reason,updated_at=excluded.updated_at WHERE excluded.revision>=flow_control_attempts.revision`,
		a.TurnID, a.Revision, a.Action, a.Status, a.Reason, a.CreatedAt, a.UpdatedAt)
	return err
}
