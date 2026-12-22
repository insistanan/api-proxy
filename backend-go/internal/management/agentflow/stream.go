package agentflow

import (
	"context"
	"reflect"
	"slices"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// RunSummary 用于目录查询和推送，不能携带运行正文或原生身份。
type RunSummary struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Source      string `json:"source"`
	Status      string `json:"status"`
	TaskCount   int    `json:"taskCount"`
	DoneCount   int    `json:"doneCount"`
	UpdatedAt   int64  `json:"updatedAt"`
	CompletedAt int64  `json:"completedAt,omitempty"`
	Revision    int64  `json:"revision"`
}

// CatalogMessage 只增删单条目录摘要。
type CatalogMessage struct {
	Kind  string      `json:"kind"`
	Run   *RunSummary `json:"run,omitempty"`
	RunID string      `json:"runId,omitempty"`
}

// RunMessage 按事务发布。普通增量按标识替换；计划修订同时发送完整任务与会话结构。
type RunMessage struct {
	Kind  string `json:"kind"`
	RunID string `json:"runId"`
	*RunDelta
}

// RunDelta 保留整体字段的零值，确保解除暂停或清空摘要时可以覆盖旧状态。
type RunDelta struct {
	BaseRevision    int64      `json:"baseRevision"`
	Revision        int64      `json:"revision"`
	Status          string     `json:"status"`
	UpdatedAt       int64      `json:"updatedAt"`
	CompletedAt     int64      `json:"completedAt,omitempty"`
	SessionID       string     `json:"sessionId,omitempty"`
	Model           string     `json:"model,omitempty"`
	ThinkingLevel   string     `json:"thinkingLevel"`
	Summary         string     `json:"summary"`
	DoneCount       int        `json:"doneCount"`
	Control         string     `json:"control"`
	ControlRevision int64      `json:"controlRevision"`
	Actions         []string   `json:"actions"`
	Steps           []Step     `json:"steps"`
	Sessions        []Session  `json:"sessions"`
	EventCount      int        `json:"eventCount"`
	Events          []RunEvent `json:"events"`
	Plan            *Plan      `json:"plan,omitempty"`
	PlanRevision    int64      `json:"planRevision"`
	ConfirmedDigest string     `json:"confirmedDigest"`
	TaskCount       int        `json:"taskCount"`
}

// ListRuns 只读取同一事务维护的计数和视图修订。归档没有可执行任务。
func (s *Store) ListRuns(ctx context.Context, limit int) ([]RunSummary, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	return sqlitedb.QueryValues(ctx, s.db, func(row sqlitedb.Scanner) (RunSummary, error) {
		var r RunSummary
		err := row.Scan(&r.ID, &r.Title, &r.Source, &r.Status, &r.TaskCount, &r.DoneCount, &r.UpdatedAt, &r.CompletedAt, &r.Revision)
		return r, err
	}, `SELECT r.id,r.title,r.source,r.status,coalesce(j.task_count,0),coalesce(j.done_count,0),r.updated_at,r.completed_at,coalesce(j.revision,1)
		FROM agent_flow_runs r LEFT JOIN flow_jobs j ON j.run_id=r.id ORDER BY r.updated_at DESC,r.id LIMIT ?`, limit)
}

func (b *broker) upsert(r Run) {
	item := RunSummary{ID: r.ID, Title: r.Title, Source: r.Source, Status: r.Status, TaskCount: r.TaskCount,
		DoneCount: r.DoneCount, UpdatedAt: r.UpdatedAt, CompletedAt: r.CompletedAt, Revision: r.Revision}
	b.catalog.publish("", CatalogMessage{Kind: "run_upsert", Run: &item})
}

// 切片内容与决策对象在转换中只替换不就地编辑。会话是指针，必须逐项保存值。
type viewBaseline struct {
	steps        []Step
	sessions     []Session
	planRevision int64
}

func captureView(e *Execution) viewBaseline {
	v := viewBaseline{steps: slices.Clone(e.Steps), sessions: make([]Session, len(e.Sessions)), planRevision: e.PlanRevision}
	for i, session := range e.Sessions {
		v.sessions[i] = *session
	}
	return v
}

func (u *update) delta(before viewBaseline) RunMessage {
	e := u.Execution
	d := &RunDelta{BaseRevision: u.Revision - 1, Revision: u.Revision, Status: u.Status, UpdatedAt: u.UpdatedAt,
		CompletedAt: u.CompletedAt, SessionID: u.SessionID, Model: u.Model, ThinkingLevel: u.ThinkingLevel,
		Summary: u.Summary, DoneCount: u.DoneCount, Control: e.Control, ControlRevision: e.ControlRevision,
		Actions: e.Actions, Steps: []Step{}, Sessions: []Session{}, EventCount: u.EventCount, Events: append([]RunEvent{}, u.events...),
		PlanRevision: e.PlanRevision, ConfirmedDigest: e.ConfirmedDigest, TaskCount: u.TaskCount}
	if e.PlanRevision != before.planRevision {
		d.Plan, d.Steps = e.Plan, slices.Clone(e.Steps)
		for _, session := range e.Sessions {
			d.Sessions = append(d.Sessions, *session)
		}
		return RunMessage{Kind: "delta", RunID: u.ID, RunDelta: d}
	}
	for i, step := range e.Steps {
		if !reflect.DeepEqual(before.steps[i], step) {
			d.Steps = append(d.Steps, step)
		}
	}
	for i, session := range e.Sessions {
		if !reflect.DeepEqual(before.sessions[i], *session) {
			d.Sessions = append(d.Sessions, *session)
		}
	}
	return RunMessage{Kind: "delta", RunID: u.ID, RunDelta: d}
}
