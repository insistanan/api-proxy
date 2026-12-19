package agentflow

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Control 按运行修订控制整张画布或一个任务。
type Control struct {
	Revision int64  `json:"revision"`
	NodeID   string `json:"nodeId"`
	Action   string `json:"action"`
	Input    string `json:"input"`
	Model    string `json:"model"`
}

func (s *Store) Control(ctx context.Context, id string, cmd Control) (Run, error) {
	if err := s.scheduler.available(); err != nil {
		return Run{}, err
	}
	cmd.Input, cmd.Model = strings.TrimSpace(cmd.Input), strings.TrimSpace(cmd.Model)
	if len(cmd.Input) > MaxContentBytes || len(cmd.Model) > 512 || ((cmd.Input != "" || cmd.Model != "") && (cmd.NodeID == "" || cmd.Action != "resume")) {
		return Run{}, fmt.Errorf("%w: 补充指令或指定模型仅适用于继续单个任务", ErrInvalid)
	}
	return s.advance(ctx, id, &cmd)
}

func pendingControl(intent string) string {
	if intent == "stop" {
		return "stopping"
	}
	return "pausing"
}

func (u *update) control(ctx context.Context, tx *sql.Tx, cmd Control) error {
	plan := u.Execution
	whole := cmd.NodeID == ""
	previousControl := plan.Control
	if !whole && plan.step(cmd.NodeID) == nil {
		return ErrNotFound
	}
	if plan.Control == "stop" && cmd.Action != "check" && cmd.Action != "stop" {
		return ErrConflict
	}
	switch cmd.Action {
	case "pause", "stop":
		if whole {
			plan.Control = cmd.Action
		}
	case "resume":
		if whole {
			if previousControl == "" {
				return ErrConflict
			}
			for _, step := range plan.Steps {
				if step.Status == "unknown" || step.Status == "pausing" || step.Status == "stopping" {
					return fmt.Errorf("%w: 请先确认所有在途控制的结果", ErrInvalid)
				}
			}
			plan.Control = ""
			if previousControl == "hold" {
				// 重启后的确认只恢复调度，不代替用户继续已暂停或中断的单个任务。
				return nil
			}
		} else if plan.Control != "" {
			return fmt.Errorf("%w: 请先恢复整个编排", ErrInvalid)
		}
	case "check":
		if whole {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if !whole && cmd.NodeID != step.NodeID {
			continue
		}
		if step.Status == RunStatusCompleted || step.Status == RunStatusCancelled || step.Status == RunStatusFailed || step.Status == "blocked" {
			if whole {
				continue
			}
			return ErrConflict
		}
		switch cmd.Action {
		case "pause", "stop":
			if (step.Intent == "stop" && cmd.Action == "pause") || (step.Intent == cmd.Action && (step.Status != "unknown" || whole && cmd.Action == "pause")) {
				continue
			}
			if whole && cmd.Action == "pause" {
				if step.Status == "interrupted" || step.Status == RunStatusWaitingDecision {
					continue
				}
				step.GroupPaused = true
			}
			step.Intent, step.RetryAt = cmd.Action, 0
			switch step.Status {
			case "running", "dispatching", "stopping", "pausing", "unknown":
				if err := u.interrupt(ctx, tx, step); err != nil {
					return err
				}
			default:
				step.Status = "paused"
				if cmd.Action == "stop" {
					step.Status, step.Decision, step.Input, step.RequestedModel = RunStatusCancelled, nil, "", ""
				}
			}
		case "resume":
			if whole && !step.GroupPaused {
				continue
			}
			step.GroupPaused = false
			if step.Status != "paused" && step.Status != "interrupted" && step.Status != "waiting_decision" && step.Status != "retrying" {
				if whole {
					continue
				}
				return ErrConflict
			}
			if step.Decision != nil && cmd.Input == "" {
				if whole {
					step.Intent, step.Status = "", "waiting_decision"
					continue
				}
				return fmt.Errorf("%w: 请先回答待决策问题", ErrInvalid)
			}
			if cmd.Input != "" && !step.Sent {
				return fmt.Errorf("%w: 任务尚未下发，不能发送补充指令", ErrInvalid)
			}
			// 问题和回答保留到下一轮确认投递，未投递时仍须用户确认回答。
			step.Status, step.Intent, step.RetryAt = "pending", "", 0
			if !whole {
				// 整体暂停再继续不改写尚在等待依赖的单任务指令。
				step.RequestedModel, step.Input = cmd.Model, cmd.Input
			}
		case "check":
			if step.Status != "unknown" && step.Status != "stopping" && step.Status != "pausing" && step.Status != "running" && step.Status != "dispatching" {
				return ErrConflict
			}
			// 只有监督确实中断且没有控制意图时才重新挂起等待。重启对账中的准备锁仍只核对一次。
			var reattach bool
			if step.Status == "unknown" {
				if err := tx.QueryRowContext(ctx, `SELECT phase='unknown' AND intent='' FROM flow_turns WHERE id=?`, step.Turn).Scan(&reattach); err != nil {
					return err
				}
			}
			u.operations = append(u.operations, operation{"observe", step.Client, TurnRequest{ID: step.Turn, Previous: step.MessageID, InspectOnly: !reattach}})
		}
	}
	return nil
}

func (u *update) interrupt(ctx context.Context, tx *sql.Tx, step *Step) error {
	// 未领取的轮次可以直接撤回。starting 可能正在切换模型，须等派发者交还会话再允许续接。
	var phase string
	err := tx.QueryRowContext(ctx, `UPDATE flow_turns SET intent=?,
		dirty=CASE WHEN phase='reserved' THEN 1 ELSE dirty END,
		phase=CASE WHEN phase='reserved' THEN 'unsent' ELSE phase END
		WHERE id=? RETURNING phase`, step.Intent, step.Turn).Scan(&phase)
	if err != nil {
		return err
	}
	wasPausing := step.Status == "pausing"
	step.Status = pendingControl(step.Intent)
	if (phase == "running" || phase == "unknown") && !wasPausing {
		// 新的中断尝试取代旧监督者的控制权；已确认的原生终态仍可由任何观察者登记。
		if _, err := tx.ExecContext(ctx, `INSERT INTO flow_control_attempts(turn_id,revision) VALUES (?,?)
			ON CONFLICT(turn_id) DO UPDATE SET revision=excluded.revision`, step.Turn, u.now); err != nil {
			return err
		}
		u.operations = append(u.operations, operation{"interrupt", step.Client, TurnRequest{ID: step.Turn, Previous: step.MessageID}})
	}
	// sending 在收到入队确认时由监督脚本再次读取控制意图，避免取消发生在入队之前。
	return nil
}

func (u *update) aggregate() {
	counts := map[string]int{}
	var deliveries []string
	for _, step := range u.Execution.Steps {
		counts[step.Status]++
		if step.Status == RunStatusCompleted {
			deliveries = append(deliveries, step.Delivery)
		}
		if step.SessionID != "" {
			u.SessionID, u.Model, u.ThinkingLevel = step.SessionID, step.Model, step.ThinkingLevel
		}
	}
	final := counts[RunStatusCompleted]+counts[RunStatusCancelled]+counts[RunStatusFailed]+counts["blocked"] == len(u.Execution.Steps)
	switch {
	case final:
		u.CompletedAt, u.Summary = u.now, strings.Join(deliveries, "\n\n")
		u.Status = RunStatusCompleted
		if counts[RunStatusFailed] > 0 {
			u.Status = RunStatusFailed
		} else if counts[RunStatusCancelled] > 0 || u.Execution.Control == "stop" {
			u.Status = RunStatusCancelled
		}
	case counts["unknown"] > 0:
		u.Status = "unknown"
	case counts["stopping"] > 0:
		u.Status = "stopping"
	case counts["pausing"] > 0:
		u.Status = "pausing"
	case u.Execution.Control == "hold" && counts["running"]+counts["dispatching"] > 0:
		u.Status = RunStatusRunning
	case u.Execution.Control != "":
		u.Status = "paused"
	case counts[RunStatusWaitingDecision] > 0:
		u.Status = RunStatusWaitingDecision
	case counts["interrupted"] > 0:
		u.Status = "interrupted"
	case counts["running"]+counts["dispatching"] > 0:
		u.Status = RunStatusRunning
	case counts["retrying"] > 0:
		u.Status = "retrying"
	default:
		u.Status = "paused"
	}
}
