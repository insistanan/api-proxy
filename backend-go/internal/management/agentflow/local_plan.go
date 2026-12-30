package agentflow

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// RunContext 只返回编排结构，不读取其他会话的聊天历史或任务正文。
type RunContext struct {
	PlanRevision int64            `json:"planRevision"`
	CurrentTask  string           `json:"currentTask,omitempty"`
	Session      string           `json:"session"`
	Sessions     []ContextSession `json:"sessions"`
	Tasks        []ContextTask    `json:"tasks"`
}

type ContextSession struct {
	ID     string `json:"id"`
	Client string `json:"client"`
}

type ContextTask struct {
	ID      string   `json:"id"`
	Session string   `json:"session"`
	Status  string   `json:"status"`
	Needs   []string `json:"needs,omitempty"`
}

type nativeAppend struct {
	ID           string           `json:"id"`
	RunID        string           `json:"runId"`
	PlanRevision int64            `json:"planRevision"`
	Sessions     []string         `json:"sessions,omitempty"`
	Tasks        []nativeTask     `json:"tasks"`
	Dependencies []TaskDependency `json:"dependencies,omitempty"`
}

func (s *Store) localPlan(ctx context.Context, source LocalSource, req localEnvelope) (LocalReceipt, error) {
	if req.Action == "context" {
		var body struct {
			RunID string `json:"runId,omitempty"`
		}
		if req.Lookup || DecodeRequest(req.Body, &body) != nil {
			return LocalReceipt{}, ErrInvalid
		}
		run, step, err := s.boundRun(ctx, source, body.RunID)
		if err != nil {
			return LocalReceipt{}, err
		}
		detail := &RunContext{PlanRevision: run.Execution.PlanRevision}
		var turn string
		for _, session := range run.Execution.Sessions {
			detail.Sessions = append(detail.Sessions, ContextSession{ID: session.ID, Client: session.Client})
			if session.NativeID == source.SessionID && session.Client == source.Client && session.Scope == source.Scope {
				detail.Session, turn = session.ID, session.Turn
			}
		}
		if step != nil {
			detail.CurrentTask = step.NodeID
		}
		for _, task := range run.Execution.Steps {
			detail.Tasks = append(detail.Tasks, ContextTask{task.NodeID, task.SessionKey, task.Status, task.Needs})
		}
		return LocalReceipt{Version: LocalProtocol, Status: "context", RunID: run.ID, Turn: turn, Context: detail}, nil
	}
	var body nativeAppend
	if err := DecodeRequest(req.Body, &body); err != nil || body.RunID == "" {
		return LocalReceipt{}, fmt.Errorf("%w: 追加任务参数无效", ErrInvalid)
	}
	// Lookup 也必须确认运行属于这个本机会话，不能查询任意运行的控制回执。
	run, _, err := s.boundRun(ctx, source, body.RunID)
	if err != nil {
		return LocalReceipt{}, err
	}
	if req.Lookup {
		return s.lookupAppend(ctx, source, run.Execution, body)
	}
	if run.Execution.Plan.Tasks[0].BriefMode && (strings.HasPrefix(source.MessageID, managedMessagePrefix) || source.Client != "opencode" || !source.SelectedSkill && !explicitRelay(source.Prompt)) {
		return LocalReceipt{}, fmt.Errorf("%w: 请从原生用户输入显式选择编排技能追加任务", ErrInvalid)
	}
	if run.Execution.Plan.Authorization.automaticRelay() &&
		(strings.HasPrefix(source.MessageID, managedMessagePrefix) || !source.SelectedSkill && !explicitRelay(source.Prompt)) {
		return LocalReceipt{}, fmt.Errorf("%w: 追加自然语言接力步骤请明确选择编排技能", ErrInvalid)
	}
	tasks := slices.Clone(body.Tasks)
	for i := range tasks {
		if session := run.Execution.session(tasks[i].Session); session != nil {
			tasks[i].Client = session.Client
		}
	}
	if err := source.loadTaskCapabilities(ctx, tasks); err != nil {
		return LocalReceipt{}, err
	}
	input, agents, err := nativeAppendInput(source, run.Execution, body)
	if err != nil {
		return LocalReceipt{}, err
	}
	if _, err := s.Append(ctx, body.RunID, input, agents); err != nil {
		return LocalReceipt{}, err
	}
	return LocalReceipt{Version: LocalProtocol, Status: "appended", RunID: body.RunID, RequestID: body.ID}, nil
}

func (s *Store) lookupAppend(ctx context.Context, source LocalSource, e *Execution, body nativeAppend) (LocalReceipt, error) {
	input, _, err := nativeAppendInput(source, e, body)
	if err != nil {
		return LocalReceipt{}, err
	}
	digest, err := appendDigest(input)
	if err != nil {
		return LocalReceipt{}, err
	}
	if _, err := lookupCommand(ctx, s.db, body.RunID, body.ID, digest, "请求编号已用于其他操作"); err != nil {
		return LocalReceipt{}, err
	}
	return LocalReceipt{Version: LocalProtocol, Status: "appended", RunID: body.RunID, RequestID: body.ID}, nil
}

// LookupAppend 只按绑定会话查询已提交的追加，即使原生轮次已结束也不依赖最新输入。
func (s *Store) LookupAppend(ctx context.Context, client, sessionID, workspace string, raw []byte) (LocalReceipt, error) {
	req, err := decodeLocal(raw)
	if err != nil {
		return LocalReceipt{}, err
	}
	var body nativeAppend
	if req.Action != "append" || !req.Lookup || DecodeRequest(req.Body, &body) != nil || body.RunID == "" {
		return LocalReceipt{}, ErrInvalid
	}
	detail, err := s.GetRun(ctx, body.RunID)
	if err != nil {
		return LocalReceipt{}, err
	}
	if detail.Run.Execution != nil {
		for _, session := range detail.Run.Execution.Sessions {
			if session.Client == client && session.NativeID == sessionID && SameWorkspace(session.Workspace, workspace) {
				if !validIdentity(client) || !validIdentity(session.Scope) || !validIdentity(sessionID) || !validIdentity(session.MessageID) {
					return LocalReceipt{}, fmt.Errorf("%w: 未确认本机请求来源", ErrInvalid)
				}
				return s.lookupAppend(ctx, LocalSource{Client: client, Scope: session.Scope, SessionID: sessionID,
					Workspace: session.Workspace, MessageID: session.MessageID}, detail.Run.Execution, body)
			}
		}
	}
	return LocalReceipt{}, fmt.Errorf("%w: 此运行不属于绑定会话", ErrConflict)
}

func nativeAppendInput(source LocalSource, e *Execution, body nativeAppend) (AppendInput, []InstalledAgent, error) {
	input := AppendInput{ID: body.ID, PlanRevision: body.PlanRevision, Dependencies: body.Dependencies}
	for _, id := range body.Sessions {
		client := source.Client
		for _, task := range body.Tasks {
			if task.Session == id && task.Client != "" {
				client = task.Client
				break
			}
		}
		input.Sessions = append(input.Sessions, SessionSpec{ID: id, Kind: SessionKindNew, Client: client,
			Workspace: filepath.Clean(source.Workspace), ThinkingLevel: "default"})
	}
	for _, task := range body.Tasks {
		client := source.Client
		if session := e.session(task.Session); session != nil {
			client = session.Client
		} else if index := slices.IndexFunc(input.Sessions, func(s SessionSpec) bool { return s.ID == task.Session }); index >= 0 {
			client = input.Sessions[index].Client
		}
		if task.Client != "" && task.Client != client {
			return AppendInput{}, nil, fmt.Errorf("%w: 同一会话不能混用客户端", ErrInvalid)
		}
		if task.UseOriginImages {
			return AppendInput{}, nil, fmt.Errorf("%w: 追加任务不能读取首次输入的图片", ErrInvalid)
		}
		input.Tasks = append(input.Tasks, task.spec(e.Plan.Authorization.AutoResume))
	}
	agents := []InstalledAgent{source.Capabilities}
	for client, agent := range source.ClientCapabilities {
		if client != source.Client {
			agents = append(agents, agent)
		}
	}
	return input, agents, nil
}
