package agentflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
)

type Control struct {
	CommandID       string   `json:"commandId"`
	ControlRevision int64    `json:"controlRevision"`
	TaskRevision    int64    `json:"taskRevision,omitempty"`
	Turn            string   `json:"turn,omitempty"`
	DecisionID      string   `json:"decisionId,omitempty"`
	NodeID          string   `json:"nodeId,omitempty"`
	Action          string   `json:"action"`
	Input           string   `json:"input,omitempty"`
	Images          []string `json:"images,omitempty"`
	Model           string   `json:"model,omitempty"`
	ThinkingLevel   string   `json:"thinkingLevel,omitempty"`
}

// ControlReceipt 只确认命令已受理，不代表原生中断已完成。重复提交返回同一笔回执。
type ControlReceipt struct {
	CommandID string `json:"commandId"`
	RunID     string `json:"runId"`
	Accepted  int64  `json:"acceptedAt"`
}

func (s *Store) Control(ctx context.Context, id string, cmd Control) (ControlReceipt, error) {
	if err := s.scheduler.available(); err != nil {
		return ControlReceipt{}, err
	}
	if !nodeIDPattern.MatchString(cmd.CommandID) || len(cmd.CommandID) < 16 || cmd.ControlRevision < 1 {
		return ControlReceipt{}, fmt.Errorf("%w: 缺少有效的控制命令编号或修订", ErrInvalid)
	}
	if cmd.Input != "" && validateTaskInput(cmd.Input) != nil || cmd.Model != "" && validateModelID(cmd.Model) != nil ||
		cmd.ThinkingLevel != "" && validateThinkingSpec(cmd.ThinkingLevel) != nil {
		return ControlReceipt{}, fmt.Errorf("%w: 请核对任务指令、模型标识和思考等级", ErrInvalid)
	}
	if cmd.Action == "message" && (cmd.NodeID == "" || cmd.Input == "") {
		return ControlReceipt{}, fmt.Errorf("%w: 请指定任务并填写补充消息", ErrInvalid)
	}
	resumeTask := cmd.Action == "resume" && cmd.NodeID != ""
	if !resumeTask && (cmd.Model != "" || cmd.ThinkingLevel != "" || cmd.DecisionID != "" ||
		cmd.Action != "message" && (cmd.Input != "" || len(cmd.Images) > 0)) {
		return ControlReceipt{}, fmt.Errorf("%w: 指令、回答或模型配置与操作不符", ErrInvalid)
	}
	if len(cmd.Images) > 0 {
		if err := validateTask(TaskSpec{Input: cmd.Input, Images: cmd.Images}); err != nil {
			return ControlReceipt{}, err
		}
		for _, id := range cmd.Images {
			if _, err := s.Image(id); err != nil {
				return ControlReceipt{}, fmt.Errorf("%w: 补充图片缺失或损坏，请重新添加", ErrInvalid)
			}
		}
	}
	digest, err := digestOf(cmd)
	if err != nil {
		return ControlReceipt{}, err
	}
	receipt := ControlReceipt{CommandID: cmd.CommandID, RunID: id}
	_, err = s.mutateRun(ctx, id, func(ctx context.Context, tx *sql.Tx, u *update) (bool, error) {
		if previous, err := lookupCommand(ctx, tx, id, cmd.CommandID, digest, "控制命令编号已用于其他操作"); !errors.Is(err, ErrNotFound) {
			receipt = previous
			return false, err
		}
		if u.CompletedAt != 0 || u.Execution.ControlRevision != cmd.ControlRevision {
			return false, ErrConflict
		}
		if err := u.control(ctx, tx, cmd); err != nil {
			return false, err
		}
		receipt.Accepted = u.now
		_, err = tx.ExecContext(ctx, `INSERT INTO flow_commands(run_id,command_id,digest,accepted_at) VALUES (?,?,?,?)`, id, cmd.CommandID, digest, u.now)
		return cmd.Action != "check", err
	})
	if err != nil {
		return ControlReceipt{}, err
	}
	return receipt, nil
}

func pendingControl(intent string) string {
	if intent == "stop" {
		return "stopping"
	}
	return "pausing"
}

func (e *Execution) actions(step *Step) []string {
	out := []string{}
	if step == nil {
		if e.Control == "stop" {
			return out
		}
		out = append(out, "stop")
		if e.Control == "" || e.Control == "hold" {
			out = append(out, "pause")
		}
		if e.Control != "" && !slices.ContainsFunc(e.Steps, func(s Step) bool {
			return s.Status == "unknown" || s.Status == "pausing" || s.Status == "stopping"
		}) {
			out = append(out, "resume")
		}
		return out
	}
	if taskTerminal(step.Status) {
		return out
	}
	if step.InFlight && step.SessionID != "" && (step.Phase == TurnQueued || step.Phase == TurnDelivered || step.Phase == TurnUnknown || step.ModelCheck) {
		out = append(out, "check")
	}
	if e.Control == "" && step.Status == RunStatusRunning && step.Phase == TurnDelivered && step.Intent == "" && step.Input == "" && step.Reason == "" {
		out = append(out, "message")
	}
	retryControl := step.InFlight && (step.Status == "unknown" || step.IntentRevision == 0) && !step.ModelCheck
	if step.Intent != "stop" || retryControl {
		out = append(out, "stop")
	}
	if e.Control != "stop" && step.Intent != "stop" && (step.Intent == "pause" && retryControl ||
		(e.Control == "" && step.Intent == "" && (step.InFlight || step.Status == "pending" || step.Status == "retrying"))) {
		out = append(out, "pause")
	}
	if e.Control == "" && !step.InFlight && !step.ModelCheck {
		switch step.Status {
		case "paused", "interrupted", RunStatusWaitingDecision, "retrying":
			out = append(out, "resume")
		}
	}
	return out
}

// 普通进展、说明文字与观察时间不参与控制资格，其他分支的进展不会使当前回答过期。
type controlKey struct {
	turn, status, intent, phase, decision     string
	model, level, requested, requestedLevel   string
	inFlight, groupPaused, modelCheck, queued bool
	intentRevision                            int64
}

func (s *Step) controlKey() controlKey {
	return controlKey{s.Turn, s.Status, s.Intent, s.Phase, s.DecisionID, s.Model, s.ThinkingLevel, s.RequestedModel,
		s.RequestedLevel, s.InFlight, s.GroupPaused, s.ModelCheck, s.QueuedMessage, s.IntentRevision}
}

func (e *Execution) refreshControls(before map[string]controlKey, previous string, completed bool) {
	if e.ControlRevision == 0 || e.Control != previous || completed {
		e.ControlRevision++
	}
	e.Actions = []string{}
	if !completed {
		e.Actions = e.actions(nil)
	}
	for i := range e.Steps {
		step := &e.Steps[i]
		if before == nil || step.controlKey() != before[step.NodeID] {
			step.ControlRevision++
		}
		step.Actions = e.actions(step)
		if completed {
			step.Actions = []string{}
		}
	}
}

func (u *update) control(ctx context.Context, tx *sql.Tx, cmd Control) error {
	e := u.Execution
	if cmd.NodeID != "" {
		step := e.step(cmd.NodeID)
		if step == nil {
			return ErrNotFound
		}
		if cmd.TaskRevision != step.ControlRevision || cmd.Turn != step.Turn || !slices.Contains(e.actions(step), cmd.Action) {
			return ErrConflict
		}
		switch cmd.Action {
		case "check":
			t, err := loadTurnTx(ctx, tx, step.Turn)
			if err != nil {
				return err
			}
			if _, err := u.target(t); err != nil {
				return err
			}
			return u.requestObservation(ctx, tx, t, step, true)
		case "message":
			step.Input, step.InputImages, step.QueuedMessage = cmd.Input, slices.Clone(cmd.Images), true
			return nil
		case "resume":
			if cmd.DecisionID != step.DecisionID {
				return ErrConflict
			}
			if step.Decision != nil && strings.TrimSpace(cmd.Input) == "" {
				return fmt.Errorf("%w: 请先回答待决策问题", ErrInvalid)
			}
			if !step.Sent && cmd.Input != "" {
				return fmt.Errorf("%w: 任务尚未下发，不能发送补充指令", ErrInvalid)
			}
			if step.QueuedMessage && cmd.Input != "" {
				cmd.Input = step.Input + "\n\n" + cmd.Input
				cmd.Images = append(slices.Clone(step.InputImages), cmd.Images...)
				if err := validateTask(TaskSpec{Input: cmd.Input, Images: cmd.Images}); err != nil {
					return err
				}
			}
			if cmd.Input != "" {
				step.Input, step.InputImages = cmd.Input, slices.Clone(cmd.Images)
			}
			step.QueuedMessage = false
			step.RequestedModel, step.RequestedLevel = cmd.Model, cmd.ThinkingLevel
			step.Status, step.Intent, step.GroupPaused, step.RetryAt = "pending", "", false, 0
			return nil
		default:
			return u.freeze(ctx, tx, step, cmd.Action)
		}
	}
	if cmd.TaskRevision != 0 || cmd.Turn != "" || !slices.Contains(e.actions(nil), cmd.Action) {
		return ErrConflict
	}
	if cmd.Action == "resume" {
		previous := e.Control
		e.Control = ""
		for i := range e.Steps {
			step := &e.Steps[i]
			if previous == "pause" && step.GroupPaused && step.Status == "paused" && !step.InFlight {
				step.Intent, step.GroupPaused, step.Status = "", false, "pending"
				switch {
				case step.Decision != nil:
					step.Status = RunStatusWaitingDecision
				case step.Input != "":
					step.Status = "interrupted"
				}
			}
		}
		return nil
	}
	e.Control = cmd.Action
	for i := range e.Steps {
		step := &e.Steps[i]
		if taskTerminal(step.Status) || step.Intent == "stop" || step.Intent == cmd.Action {
			continue
		}
		if cmd.Action == "pause" {
			if step.Status == "paused" || step.Status == "interrupted" || (step.Decision != nil && !step.InFlight) || step.ModelCheck {
				continue
			}
			step.GroupPaused = true
		}
		if err := u.freeze(ctx, tx, step, cmd.Action); err != nil {
			return err
		}
	}
	return nil
}

func (u *update) freeze(ctx context.Context, tx *sql.Tx, step *Step, action string) error {
	step.Intent, step.RetryAt, step.IntentRevision = action, 0, u.now
	if !step.InFlight {
		step.Status = "paused"
		if action == "stop" {
			step.Status, step.Decision, step.DecisionID = RunStatusCancelled, nil, ""
			step.Input, step.InputImages, step.QueuedMessage = "", nil, false
			step.GroupPaused = false
		}
		return nil
	}
	t, err := loadTurnTx(ctx, tx, step.Turn)
	if err != nil {
		return err
	}
	if t.Ended {
		return ErrConflict
	}
	t.Intent = action
	if t.Phase == TurnReserved {
		t.Phase, t.Reason, t.ObserveAt = TurnUnsent, "控制请求在派发前到达，输入未发送", 0
	}
	return u.record(ctx, tx, t)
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
	case u.Execution.Control == "hold" && counts[RunStatusRunning]+counts["dispatching"] > 0:
		u.Status = RunStatusRunning
	case u.Execution.Control != "":
		u.Status = "paused"
	case counts[RunStatusWaitingDecision] > 0:
		u.Status = RunStatusWaitingDecision
	case counts["interrupted"] > 0:
		u.Status = "interrupted"
	case counts[RunStatusRunning]+counts["dispatching"] > 0:
		u.Status = RunStatusRunning
	case counts["retrying"] > 0:
		u.Status = "retrying"
	default:
		u.Status = "paused"
	}
}
