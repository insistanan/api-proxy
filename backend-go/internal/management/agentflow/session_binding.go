package agentflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// boundRun 以未结束的编排及原生会话定位归属，不把每条人工输入当成新编排。
func (s *Store) boundRun(ctx context.Context, source nativeInput, runID string) (Run, *Step, error) {
	ids, err := sqlitedb.QueryValues(ctx, s.db, func(row sqlitedb.Scanner) (string, error) {
		var id string
		err := row.Scan(&id)
		return id, err
	}, `SELECT DISTINCT r.id FROM agent_flow_runs r JOIN flow_turns t ON t.run_id=r.id
		JOIN flow_jobs j ON j.run_id=r.id WHERE (r.completed_at=0 OR r.id=?) AND t.client=? AND t.scope=? AND t.native_session=?`,
		runID, source.Client, source.Scope, source.SessionID)
	if err != nil {
		return Run{}, nil, err
	}
	var found Run
	var current *Step
	for _, id := range ids {
		if runID != "" && runID != id {
			continue
		}
		detail, err := s.GetRun(ctx, id)
		if err != nil {
			return Run{}, nil, err
		}
		for _, session := range detail.Run.Execution.Sessions {
			if session.NativeID != source.SessionID || session.Client != source.Client || session.Scope != source.Scope {
				continue
			}
			if !SameWorkspace(session.Workspace, source.Workspace) {
				return Run{}, nil, fmt.Errorf("%w: 原生会话工作区已变化", ErrConflict)
			}
			if found.ID != "" {
				return Run{}, nil, fmt.Errorf("%w: 此会话关联多个运行，请明确指定 runId", ErrConflict)
			}
			found = detail.Run
			for i := range found.Execution.Steps {
				step := &found.Execution.Steps[i]
				if step.SessionKey == session.ID && step.Sent && !taskTerminal(step.Status) {
					if current != nil {
						return Run{}, nil, fmt.Errorf("%w: 此会话存在多个未完成任务，请先核对运行", ErrConflict)
					}
					current = step
				}
			}
		}
	}
	if found.ID == "" {
		return Run{}, nil, ErrNotFound
	}
	return found, current, nil
}

func (s *Store) continueNative(ctx context.Context, source nativeInput, req connectRequest, reg registration) (connectReceipt, error) {
	run, target, err := s.boundRun(ctx, source, req.RunID)
	if err != nil {
		return connectReceipt{}, err
	}
	if req.Plan != nil || req.Handoff != nil || target == nil {
		return connectReceipt{}, fmt.Errorf("%w: 此会话属于运行 %s；追加任务请使用 context 和 append，不要重新创建计划", ErrConflict, run.ID)
	}
	if validateTaskInput(source.Prompt) != nil || validateModelID(source.Model) != nil || validateThinkingSpec(source.ThinkingLevel) != nil {
		return connectReceipt{}, fmt.Errorf("%w: 原生输入或当前模型配置无效", ErrInvalid)
	}
	images, missing := s.nativePreviews(source.Images)
	receipt := connectReceipt{RunID: run.ID, Turn: rand.Text(), MissingImages: missing + source.MissingImages}
	_, err = s.mutateRun(ctx, run.ID, func(ctx context.Context, tx *sql.Tx, u *update) (bool, error) {
		step := u.Execution.step(target.NodeID)
		if step == nil || step.Turn != target.Turn || !step.Sent || taskTerminal(step.Status) || step.Intent == "stop" || u.Execution.Control == "stop" {
			return false, ErrConflict
		}
		old, err := loadTurnTx(ctx, tx, step.Turn)
		if err != nil {
			return false, err
		}
		if old.MessageID == source.MessageID {
			return false, fmt.Errorf("%w: 本条输入已登记，请使用原编号查询", ErrConflict)
		}
		if !old.Delivered && old.Phase != TurnUnsent {
			return false, fmt.Errorf("%w: 上一次网关输入的投递结果未知，请先核对", ErrConflict)
		}
		if step.Input != "" && old.Delivered {
			return false, fmt.Errorf("%w: 已有补充消息等待发送，请先在运行监控核对", ErrConflict)
		}
		// 只结束旧的跟踪轮次，不宣称业务完成；新输入已经在原生会话执行，不能再次发送。
		if !old.Ended {
			old.Phase, old.Ended, old.EndOutcome, old.ObserveAt = TurnEnded, true, OutcomeSuperseded, 0
			old.EndIdle, old.Reason = source.PreviousIdle, "用户在原会话继续，已接续到同一任务的新轮次"
			if err := saveTurnTx(ctx, tx, old); err != nil {
				return false, err
			}
		}
		t := &turnRecord{ID: receipt.Turn, RunID: run.ID, NodeID: step.NodeID, SessionKey: step.SessionKey,
			Client: source.Client, Scope: source.Scope, NativeSession: source.SessionID, MessageID: source.MessageID,
			Phase: TurnDelivered, Delivered: true, InputKind: "instruction", Input: source.Prompt, Images: images,
			Model: source.Model, ThinkingLevel: source.ThinkingLevel, CreatedAt: u.now, UpdatedAt: u.now}
		if err := insertTurnTx(ctx, tx, t, source.PreviousIdle); err != nil {
			return false, err
		}
		if err := insertRegistration(ctx, tx, req.ID, reg, receipt); err != nil {
			return false, err
		}
		step.Turn, step.ModelCheck, step.Recovery, step.RetryAt = t.ID, false, "", 0
		step.MissingImages = receipt.MissingImages
		return true, u.record(ctx, tx, t)
	})
	return receipt, err
}
