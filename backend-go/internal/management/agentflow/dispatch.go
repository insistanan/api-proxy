package agentflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type turnSnapshot struct {
	title    string
	turn     *turnRecord
	session  *Session
	step     Step
	boundary turnBoundary
}

func (s *Store) snapshot(ctx context.Context, op operation) (turnSnapshot, error) {
	return sqlitedb.ReadSnapshot(ctx, s.db, "AgentFlow", turnSnapshot{}, func(tx *sql.Tx) (turnSnapshot, error) {
		run, err := loadRunTx(ctx, tx, op.runID)
		if err != nil {
			return turnSnapshot{}, err
		}
		run.Execution, err = loadExecution(ctx, tx, run.ID)
		if err != nil {
			return turnSnapshot{}, err
		}
		t, err := loadTurnTx(ctx, tx, op.turnID)
		if err != nil {
			return turnSnapshot{}, err
		}
		u := update{Run: run}
		step, err := u.target(t)
		if err != nil {
			return turnSnapshot{}, err
		}
		b, err := loadBoundaryTx(ctx, tx, t.ID)
		if err != nil {
			return turnSnapshot{}, err
		}
		if b.DeliveryConfirmed != t.Delivered || b.EndIdle != t.EndIdle {
			return turnSnapshot{}, fmt.Errorf("%w: 轮次边界不一致", ErrInvalid)
		}
		if op.interrupt != nil {
			a, err := loadAttemptTx(ctx, tx, t.ID)
			if err != nil {
				return turnSnapshot{}, err
			}
			if a == nil || a.Status != "requested" || a.Revision != op.interrupt.Revision || a.Revision != step.IntentRevision || a.Action != t.Intent ||
				t.Intent != op.interrupt.Action || (t.Phase != TurnQueued && t.Phase != TurnDelivered) || !b.RecallRequested {
				return turnSnapshot{}, errStaleTurn
			}
		}
		return turnSnapshot{run.Title, t, run.Execution.session(t.SessionKey), *step, b}, nil
	})
}

func (s *Store) prepareTurn(ctx context.Context, op operation) error {
	snap, err := s.snapshot(ctx, op)
	if err != nil || snap.turn.Phase != TurnReserved {
		return err
	}
	t := snap.turn
	driver, err := s.driver(ctx, t.Client, t.Scope)
	if err != nil {
		return s.rejectReserved(ctx, op, "受管驱动或客户端实例不可用")
	}
	if s.gate == nil || s.gate(ctx, t.Client) != nil {
		return s.rejectReserved(ctx, op, "编排技能不可用，请核对安装和启用状态")
	}
	for _, id := range t.Images {
		if _, err := s.Image(id); err != nil {
			return s.rejectReserved(ctx, op, "待发送图片缺失或损坏，请重新添加")
		}
	}
	if t.NativeSession == "" {
		if err := s.createSession(ctx, op, driver, snap); err != nil {
			return err
		}
	}
	return s.sendTurn(ctx, op, driver)
}

func (s *Store) rejectReserved(ctx context.Context, op operation, reason string) error {
	_, err := s.mutateTurn(ctx, op.runID, op.turnID, func(_ *update, t *turnRecord, _ *Step) (bool, error) {
		if t.Phase != TurnReserved {
			return false, nil
		}
		t.Phase, t.Reason, t.ObserveAt = TurnUnsent, reason, 0
		return true, nil
	})
	return err
}

func (s *Store) createSession(ctx context.Context, op operation, driver AgentDriver, snap turnSnapshot) error {
	_, err := s.mutateTurn(ctx, op.runID, op.turnID, func(u *update, t *turnRecord, _ *Step) (bool, error) {
		if t.Phase != TurnReserved || t.NativeSession != "" || t.Intent != "" || u.Execution.Control != "" || t.ObserveAt <= u.now {
			return false, errStaleTurn
		}
		t.Phase, t.ObserveAt = TurnPreparing, u.now+operationTimeout.Milliseconds()
		return true, nil
	})
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	t := snap.turn
	identity, callErr := driver.Create(callCtx, CreateSessionRequest{TurnID: t.ID, RunID: t.RunID, Title: snap.title,
		Client: t.Client, Workspace: snap.session.Workspace, Model: t.Model, ThinkingLevel: t.ThinkingLevel})
	// 即使停机取消了调用，已收到的会话身份仍须在关闭存储前登记。
	recordCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), observeLease)
	defer finish()
	_, err = s.mutateTurn(recordCtx, op.runID, op.turnID, func(u *update, t *turnRecord, _ *Step) (bool, error) {
		if t.Phase != TurnPreparing && (t.Phase != TurnUnknown || t.NativeSession != "") {
			return false, errStaleTurn
		}
		t.ObserveAt = 0
		if callErr != nil {
			kind, reason := driverReason(callErr, "创建会话结果未知")
			t.Phase, t.Reason = TurnUnknown, reason
			if kind == DriverRejected {
				t.Phase = TurnUnsent
			}
			return true, nil
		}
		if !validIdentity(identity.SessionID) {
			t.Phase, t.Reason = TurnUnknown, "创建回执缺少会话身份，请核对原生客户端"
			return true, nil
		}
		t.NativeSession = identity.SessionID
		session := u.Execution.session(t.SessionKey)
		session.ObservedModel, session.ObservedThinkingLevel = identity.Model, identity.ThinkingLevel
		switch {
		case identity.Model != t.Model || identity.ThinkingLevel != t.ThinkingLevel:
			t.Phase, t.Reason, t.ObserveAt = TurnUnsent, "新会话配置不符，输入未发送", u.now
		case t.Phase == TurnUnknown || t.Intent != "" || u.Execution.Control != "" || ctx.Err() != nil || callCtx.Err() != nil:
			t.Phase, t.Reason = TurnUnsent, "会话已创建，输入未发送"
		default:
			// 此时还未发送，下一事务重新复核控制意图后才允许发送。
			t.ObserveAt = u.now + operationTimeout.Milliseconds()
		}
		return true, nil
	})
	if err != nil && validIdentity(identity.SessionID) && callErr == nil {
		// 只补写已知身份，不重做创建，也不在回执状态不确定时继续发送。
		_, reconcileErr := s.mutateTurn(recordCtx, op.runID, op.turnID, func(_ *update, t *turnRecord, _ *Step) (bool, error) {
			if t.Phase != TurnPreparing || (t.NativeSession != "" && t.NativeSession != identity.SessionID) {
				return false, nil
			}
			t.NativeSession, t.Phase, t.ObserveAt = identity.SessionID, TurnUnsent, t.UpdatedAt
			t.Reason = "已核对创建回执，输入尚未发送"
			return true, nil
		})
		return errors.Join(err, reconcileErr)
	}
	return err
}

func (s *Store) sendTurn(ctx context.Context, op operation, driver AgentDriver) error {
	snap, err := s.snapshot(ctx, op)
	if err != nil {
		return err
	}
	t, session := snap.turn, snap.session
	if t.Phase != TurnReserved && t.Phase != TurnPreparing {
		return nil
	}
	if t.NativeSession == "" || driver.ID() != t.Client || driver.Scope() != t.Scope || session.EndIdle != snap.boundary.PreviousIdle {
		return fmt.Errorf("%w: 发送前会话或边界已变化", ErrConflict)
	}
	req := SendRequest{TurnID: t.ID, RunID: t.RunID, Title: snap.title, Client: t.Client,
		Workspace: session.Workspace, SessionID: t.NativeSession, MessageID: t.MessageID,
		PreviousMessageID: session.MessageID, PreviousIdle: snap.boundary.PreviousIdle,
		Model: t.Model, ThinkingLevel: t.ThinkingLevel, Prompt: t.Input, Images: t.Images,
		AllowModelChange:    session.ObservedModel != "" && session.ObservedModel != t.Model,
		AllowThinkingChange: session.ObservedThinkingLevel != "" && session.ObservedThinkingLevel != t.ThinkingLevel}
	var send bool
	_, err = s.mutateTurn(ctx, op.runID, op.turnID, func(u *update, current *turnRecord, step *Step) (bool, error) {
		if current.Phase != t.Phase || current.NativeSession != t.NativeSession || current.MessageID != t.MessageID || current.ObserveAt <= u.now {
			return false, errStaleTurn
		}
		if current.Intent != "" || u.Execution.Control != "" {
			current.Phase, current.Reason, current.ObserveAt = TurnUnsent, "派发前收到控制请求，输入未发送", 0
			return true, nil
		}
		if (req.AllowModelChange && step.RequestedModel == "" && (step.Sent || u.Execution.taskSpec(step.NodeID).Model == "")) ||
			(req.AllowThinkingChange && step.RequestedLevel == "" && step.Sent) {
			current.Phase, current.Reason, current.ObserveAt = TurnUnsent, "原生配置已变化，请确认本次模型和思考等级", 0
			return true, nil
		}
		current.Phase, current.ObserveAt = TurnSending, u.now+operationTimeout.Milliseconds()
		send = true
		return true, nil
	})
	if err != nil || !send {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	receipt, callErr := driver.Send(callCtx, req)
	recordCtx, finish := context.WithTimeout(context.WithoutCancel(ctx), observeLease)
	defer finish()
	_, err = s.mutateTurn(recordCtx, op.runID, op.turnID, func(u *update, current *turnRecord, _ *Step) (bool, error) {
		if current.Phase != TurnSending || current.Delivered || current.Ended {
			return false, nil
		}
		current.ObserveAt = 0
		switch {
		case callErr != nil:
			kind, reason := driverReason(callErr, "发送结果未知")
			current.Phase, current.Reason = TurnUnknown, reason
			if kind == DriverRejected {
				current.Phase = TurnUnsent
				if req.AllowModelChange || req.AllowThinkingChange {
					current.ObserveAt = u.now
				}
			}
		case !receipt.Queued || receipt.MessageID != req.MessageID:
			current.Phase, current.Reason = TurnUnknown, "入队回执与预留消息不符，正在核对原消息"
		default:
			current.Phase, current.Reason = TurnQueued, ""
		}
		return true, nil
	})
	// 写回失败时，发送中已持久化到期时间；只转入原消息核对，绝不再次调用 Send。
	return err
}
