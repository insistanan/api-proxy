package agentflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

// TaskDependency 可给尚未派发的任务增加前置条件，不能改写在途或已完成任务。
type TaskDependency struct {
	Task  string   `json:"task"`
	Needs []string `json:"needs"`
}

// AppendInput 是同一运行内的一次计划修订。新增任务与新增前置条件原子提交。
type AppendInput struct {
	ID           string           `json:"id"`
	PlanRevision int64            `json:"planRevision"`
	Sessions     []SessionSpec    `json:"sessions,omitempty"`
	Tasks        []TaskSpec       `json:"tasks"`
	Dependencies []TaskDependency `json:"dependencies,omitempty"`
}

type commandQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func lookupCommand(ctx context.Context, q commandQuerier, runID, commandID, digest, conflictMsg string) (ControlReceipt, error) {
	receipt := ControlReceipt{CommandID: commandID, RunID: runID}
	var previous string
	err := q.QueryRowContext(ctx, `SELECT digest,accepted_at FROM flow_commands WHERE run_id=? AND command_id=?`, runID, commandID).
		Scan(&previous, &receipt.Accepted)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt, ErrNotFound
	}
	if err != nil {
		return ControlReceipt{}, err
	}
	if previous != digest {
		return ControlReceipt{}, fmt.Errorf("%w: %s", ErrConflict, conflictMsg)
	}
	return receipt, nil
}

func appendDigest(input AppendInput) (string, error) {
	return digestOf(struct {
		Action string
		Input  AppendInput
	}{"append", input})
}

// Append 不重启运行，不重发已有任务，也不解除暂停或停止。
func (s *Store) Append(ctx context.Context, id string, input AppendInput, agents []InstalledAgent) (ControlReceipt, error) {
	if err := s.scheduler.available(); err != nil {
		return ControlReceipt{}, err
	}
	if !nodeIDPattern.MatchString(input.ID) || len(input.ID) < 16 || input.PlanRevision < 1 || len(input.Tasks) == 0 {
		return ControlReceipt{}, fmt.Errorf("%w: 缺少追加请求编号、计划修订或新任务", ErrInvalid)
	}
	for _, task := range input.Tasks {
		if task.BriefMode {
			return ControlReceipt{}, fmt.Errorf("%w: 追加任务不能指定接力历史权限", ErrInvalid)
		}
	}
	digest, err := appendDigest(input)
	if err != nil {
		return ControlReceipt{}, err
	}
	if previous, err := lookupCommand(ctx, s.db, id, input.ID, digest, "请求编号已用于其他操作"); !errors.Is(err, ErrNotFound) {
		return previous, err
	}
	detail, err := s.GetRun(ctx, id)
	if err != nil {
		return ControlReceipt{}, err
	}
	if detail.Run.Execution == nil || detail.Run.CompletedAt != 0 || detail.Run.Execution.Control == "stop" {
		return ControlReceipt{}, fmt.Errorf("%w: 运行已结束或正在停止，不能追加任务", ErrConflict)
	}
	admitted, err := extendExecution(detail.Run.Execution, input, agents)
	if err != nil {
		return ControlReceipt{}, err
	}
	if err := s.admit(ctx, admitted); err != nil {
		return ControlReceipt{}, err
	}
	for _, task := range input.Tasks {
		for _, image := range task.Images {
			if _, err := s.Image(image); err != nil {
				return ControlReceipt{}, fmt.Errorf("%w: 待追加图片缺失或损坏", ErrInvalid)
			}
		}
	}
	receipt := ControlReceipt{CommandID: input.ID, RunID: id}
	_, err = s.mutateRun(ctx, id, func(ctx context.Context, tx *sql.Tx, u *update) (bool, error) {
		if previous, err := lookupCommand(ctx, tx, id, input.ID, digest, "请求编号已用于其他操作"); !errors.Is(err, ErrNotFound) {
			receipt = previous
			return false, err
		}
		if u.CompletedAt != 0 || u.Execution.Control == "stop" {
			return false, ErrConflict
		}
		next, err := extendExecution(u.Execution, input, agents)
		if err != nil {
			return false, err
		}
		for _, session := range next.Sessions {
			if session.Scope == "" {
				session.Scope = admitted.session(session.ID).Scope
			}
		}
		u.Execution, receipt.Accepted = next, u.now
		_, err = tx.ExecContext(ctx, `INSERT INTO flow_commands(run_id,command_id,digest,accepted_at) VALUES (?,?,?,?)`, id, input.ID, digest, u.now)
		return true, err
	})
	return receipt, err
}

func extendExecution(e *Execution, input AppendInput, agents []InstalledAgent) (*Execution, error) {
	if e.PlanRevision != input.PlanRevision {
		return nil, fmt.Errorf("%w: 计划已更新，请重新读取后追加", ErrConflict)
	}
	plan := *e.Plan
	plan.Sessions, plan.Tasks = slices.Clone(plan.Sessions), slices.Clone(plan.Tasks)
	for _, session := range input.Sessions {
		if e.session(session.ID) != nil || (session.Kind != "" && session.Kind != SessionKindNew) {
			return nil, fmt.Errorf("%w: 只能增加新会话，不能替换已有会话", ErrInvalid)
		}
		session.Kind = SessionKindNew
		plan.Sessions = append(plan.Sessions, session)
	}
	for _, task := range input.Tasks {
		if e.step(task.ID) != nil {
			return nil, fmt.Errorf("%w: 新任务编号 %s 已存在", ErrInvalid, task.ID)
		}
		plan.Tasks = append(plan.Tasks, task)
	}
	if err := addDependencies(&plan, e, input.Dependencies); err != nil {
		return nil, err
	}
	ordered, err := orderTasks(plan.Tasks)
	if err != nil {
		return nil, err
	}
	plan.Tasks = ordered
	next, err := newExecution(&plan, plan.Authorization.Source == AuthSourceNative)
	if err != nil {
		return nil, err
	}
	next.Control, next.ControlRevision, next.Actions = e.Control, e.ControlRevision, slices.Clone(e.Actions)
	next.PlanRevision = e.PlanRevision + 1
	for i, session := range next.Sessions {
		if old := e.session(session.ID); old != nil {
			copy := *old
			next.Sessions[i] = &copy
		}
	}
	for i, task := range plan.Tasks {
		if old := e.step(task.ID); old != nil {
			next.Steps[i] = *old
			next.Steps[i].Needs = slices.Clone(task.Needs)
			continue
		}
		session := next.session(task.Session)
		model, level := next.Steps[i].Model, next.Steps[i].ThinkingLevel
		if e.session(task.Session) != nil {
			model = FirstNonEmpty(task.Model, session.ObservedModel, session.Model, model)
			if task.Model == "" {
				level = FirstNonEmpty(task.ThinkingLevel, session.ObservedThinkingLevel, session.ThinkingLevel, level)
			}
		}
		agentIndex := slices.IndexFunc(agents, func(a InstalledAgent) bool { return a.ID == session.Client })
		if agentIndex < 0 {
			return nil, fmt.Errorf("%w: 客户端 %s 不可用", ErrInvalid, session.Client)
		}
		agent := agents[agentIndex]
		if !agent.Installed || !agent.Managed || agent.SkillError != "" || agent.ConfigError != "" {
			return nil, fmt.Errorf("%w: %s", ErrInvalid, FirstNonEmpty(agent.SkillError, agent.ConfigError, "客户端未安装或不可调度"))
		}
		requested := model
		if e.session(task.Session) != nil {
			// 已有会话的执行中配置可变，历史观察值不是此次指定的模型。
			requested = task.Model
		}
		if err := checkModelCapability(requested, level, agent); err != nil {
			return nil, fmt.Errorf("任务 %s：%w", task.ID, err)
		}
		next.Steps[i].Model, next.Steps[i].ThinkingLevel = model, level
		session.bind(&next.Steps[i])
	}
	return next, next.index()
}

func addDependencies(plan *Plan, e *Execution, dependencies []TaskDependency) error {
	for _, dependency := range dependencies {
		step := e.step(dependency.Task)
		if step == nil || step.Sent || step.Turn != "" || step.Status != "pending" {
			return fmt.Errorf("%w: 只能给尚未派发的已有任务增加前置条件", ErrConflict)
		}
		index := slices.IndexFunc(plan.Tasks, func(t TaskSpec) bool { return t.ID == dependency.Task })
		task := &plan.Tasks[index]
		task.Needs = slices.Clone(task.Needs)
		for _, need := range dependency.Needs {
			if !slices.Contains(task.Needs, need) {
				task.Needs = append(task.Needs, need)
			}
		}
	}
	return nil
}
