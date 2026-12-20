package agentflow

import (
	"context"
	"database/sql"
	"slices"
)

func (s *Store) observeTurn(ctx context.Context, op operation) error {
	snap, err := s.snapshot(ctx, op)
	if err != nil || snap.turn.Ended || snap.turn.ObserveAt != op.lease || snap.step.ModelCheck != op.observe.ConfigOnly {
		return err
	}
	var result ObserveResult
	driver, callErr := s.driver(ctx, snap.turn.Client, snap.turn.Scope)
	if callErr == nil {
		callCtx, cancel := context.WithTimeout(ctx, observeLease)
		defer cancel()
		result, callErr = driver.Observe(callCtx, *op.observe)
	}
	if callErr != nil {
		_, reason := driverReason(callErr, "无法核对原生轮次")
		// 驱动可能已核对目标输入和前一边界，随后读取权限或表单失败。
		// 保留已确认的投递事实，失败的观察不能证明结束或配置变更。
		result = ObserveResult{State: ObserveUnknown, Reason: reason, Delivered: result.Delivered}
	}
	return s.acceptObservation(ctx, op, result)
}

// 过期的观察不能覆盖新一轮核对、撤回或投递回执。404、空队列和缺失边界都不是结束证明。
func (s *Store) acceptObservation(ctx context.Context, op operation, result ObserveResult) error {
	_, err := s.mutateRun(ctx, op.runID, func(ctx context.Context, tx *sql.Tx, u *update) (bool, error) {
		t, err := loadTurnTx(ctx, tx, op.turnID)
		if err != nil {
			return false, err
		}
		step, err := u.target(t)
		if err != nil {
			return false, err
		}
		req := op.observe
		if t.Ended || t.ObserveAt != op.lease || req.ConfigOnly != step.ModelCheck || req.MessageID != t.MessageID || req.SessionID != t.NativeSession {
			return false, nil
		}
		u.inspect = req.InspectOnly
		phase, delivered, reason := t.Phase, t.Delivered, t.Reason
		t.ObserveAt, t.UpdatedAt = u.now+observePollInterval.Milliseconds(), u.now
		session := u.Execution.session(t.SessionKey)
		if req.ConfigOnly {
			if t.Phase != TurnUnsent || result.State != ObserveConfig || validateModelID(result.Model) != nil || validateThinkingSpec(result.ThinkingLevel) != nil {
				return false, saveTurnTx(ctx, tx, t)
			}
			session.ObservedModel, session.ObservedThinkingLevel = result.Model, result.ThinkingLevel
			t.ObserveAt, t.Reason = 0, "已核对原生配置，输入未投递"
			if session.Model != "" && (session.Model != result.Model || session.ThinkingLevel != result.ThinkingLevel) {
				t.Reason = "原生配置与上次投递不一致，请明确选择模型和思考等级"
			}
			return true, u.record(ctx, tx, t)
		}
		if phase != TurnQueued && phase != TurnDelivered && phase != TurnUnknown {
			return false, nil
		}
		t.Delivered = t.Delivered || result.Delivered
		t.Reason = result.Reason
		switch result.State {
		case ObserveQueued, ObserveRunning, ObservePending:
			t.Phase = TurnQueued
			if t.Delivered {
				t.Phase = TurnDelivered
			}
		case ObserveEnded, ObserveSuperseded:
			outcome := result.EndOutcome
			if result.State == ObserveSuperseded {
				outcome = OutcomeSuperseded
			}
			if !t.Delivered || !validIdentity(result.EndIdle) || result.EndIdle == req.PreviousIdle ||
				!slices.Contains([]string{OutcomeSucceeded, OutcomeFailed, OutcomeInterrupted, OutcomeSuperseded}, outcome) {
				t.Phase, t.Reason = TurnUnknown, "缺少目标输入的投递或结束证据，正在核对"
				break
			}
			t.Phase, t.Ended, t.EndIdle, t.EndOutcome, t.ObserveAt = TurnEnded, true, result.EndIdle, outcome, 0
		default:
			t.Phase, t.Reason = TurnUnknown, firstValue(result.Reason, "无法确认目标原生轮次，正在核对")
		}
		configChanged := (result.Model != "" && result.Model != session.ObservedModel) ||
			(result.ThinkingLevel != "" && result.ThinkingLevel != session.ObservedThinkingLevel)
		if step.RequiresConfig || (result.Model != "" && result.Model != t.Model) || (result.ThinkingLevel != "" && result.ThinkingLevel != t.ThinkingLevel) {
			step.RequiresConfig = true
			t.Reason = "原生模型或等级与本次授权不符，请核对客户端"
			if t.Ended {
				t.EndOutcome = OutcomeSuperseded
			} else {
				t.Phase = TurnUnknown
			}
		}
		if !configChanged && t.Phase == phase && delivered == t.Delivered && reason == t.Reason {
			return false, saveTurnTx(ctx, tx, t)
		}
		if err := u.record(ctx, tx, t); err != nil {
			return false, err
		}
		if result.Model != "" {
			session.ObservedModel = result.Model
		}
		if result.ThinkingLevel != "" {
			session.ObservedThinkingLevel = result.ThinkingLevel
		}
		return true, nil
	})
	return err
}

func (s *Store) interruptTurn(ctx context.Context, op operation) error {
	snap, err := s.snapshot(ctx, op)
	if err != nil {
		return err
	}
	req := op.interrupt
	if req.SessionID != snap.turn.NativeSession || req.MessageID != snap.turn.MessageID || req.PreviousIdle != snap.boundary.PreviousIdle {
		return errStaleTurn
	}
	var result InterruptResult
	driver, callErr := s.driver(ctx, snap.turn.Client, snap.turn.Scope)
	if callErr == nil {
		callCtx, cancel := context.WithTimeout(ctx, operationTimeout)
		defer cancel()
		// 驱动还须在实际操作前核对原生消息和队列。会话级中断并非按消息原子中断。
		result, callErr = driver.Interrupt(callCtx, *req)
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), observeLease)
	defer cancel()
	return s.finishInterrupt(recordCtx, req, result, callErr)
}

func (s *Store) finishInterrupt(ctx context.Context, req *InterruptRequest, result InterruptResult, callErr error) error {
	_, err := s.mutateRun(ctx, req.RunID, func(ctx context.Context, tx *sql.Tx, u *update) (bool, error) {
		a, err := loadAttemptTx(ctx, tx, req.TurnID)
		if err != nil || a == nil || a.Revision != req.Revision || a.Action != req.Action || a.Status != "requested" {
			return false, err
		}
		t, err := loadTurnTx(ctx, tx, req.TurnID)
		if err != nil {
			return false, err
		}
		step, err := u.target(t)
		if err != nil || t.Ended || t.Intent != req.Action || step.IntentRevision != req.Revision || t.MessageID != req.MessageID || t.NativeSession != req.SessionID {
			return false, err
		}
		a.UpdatedAt, a.Status = u.now, result.Status
		t.ObserveAt = 0
		switch {
		case callErr != nil:
			kind, reason := driverReason(callErr, "中断结果未知")
			a.Status, a.Reason = "unknown", reason
			if kind != DriverUnknown {
				a.Status = "failed"
			}
			t.Phase, t.Reason = TurnUnknown, reason
		case result.Status == InterruptRecalled && !t.Delivered:
			t.Phase, t.Reason = TurnUnsent, "已撤回原生排队输入"
			session := u.Execution.session(t.SessionKey)
			if session.Model != "" && (session.Model != t.Model || session.ThinkingLevel != t.ThinkingLevel) {
				t.ObserveAt = u.now
			}
		case result.Status == InterruptInterrupted || result.Status == InterruptAlreadyEnded:
			// 受理不是结束；立即核对原消息。
		default:
			a.Status, a.Reason = "unknown", "中断回执与原生投递状态不符"
			t.Phase, t.Reason = TurnUnknown, a.Reason
		}
		if a.Status == "failed" || a.Status == "unknown" {
			step.IntentRevision = 0
		}
		if err := upsertAttemptTx(ctx, tx, *a); err != nil {
			return false, err
		}
		return true, u.record(ctx, tx, t)
	})
	return err
}
