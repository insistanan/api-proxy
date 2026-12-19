package agentflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// LaunchInput 使用本次启动的独立画布快照，不要求覆盖模板。
type LaunchInput struct {
	ID     string    `json:"id"`
	FlowID string    `json:"flowId"`
	Graph  FlowInput `json:"graph"`
}

// Launch 在执行第一个外部操作前提交整张画布、绑定和运行标识。
func (s *Store) Launch(ctx context.Context, input LaunchInput, agents []InstalledAgent) (RunDetail, error) {
	if !nodeIDPattern.MatchString(input.ID) || len(input.ID) < 16 || s.resolve == nil {
		return RunDetail{}, fmt.Errorf("%w: 无效的启动请求", ErrInvalid)
	}
	if err := s.scheduler.available(); err != nil {
		return RunDetail{}, err
	}
	id := "web-" + input.ID
	input.FlowID = strings.TrimSpace(input.FlowID)
	if err := input.Graph.validate(); err != nil {
		return RunDetail{}, err
	}
	if previous, err := s.matchLaunch(ctx, id, input); !errors.Is(err, ErrNotFound) {
		return previous, err
	}
	plan, err := compilePlan(input.Graph, agents)
	if err != nil {
		return RunDetail{}, err
	}
	if err := s.checkImages(input.Graph); err != nil {
		return RunDetail{}, err
	}
	first := plan.Steps[0]
	detail, err := s.createRun(ctx, CreateRunInput{
		FlowID: input.FlowID, Title: input.Graph.Name, Source: RunSourceWeb, Graph: &input.Graph,
		Client: first.Client, Workspace: first.Workspace, Model: first.Model, ThinkingLevel: first.ThinkingLevel,
	}, id, &plan)
	if errors.Is(err, ErrConflict) {
		// 两个相同请求可能同时错过首次查询，唯一键只允许其中一个提交。
		previous, matchErr := s.matchLaunch(ctx, id, input)
		if errors.Is(matchErr, ErrNotFound) {
			return RunDetail{}, fmt.Errorf("%w: 此次运行记录已删除，不能重发原启动请求", ErrConflict)
		}
		return previous, matchErr
	}
	return detail, err
}

func (s *Store) matchLaunch(ctx context.Context, id string, input LaunchInput) (RunDetail, error) {
	detail, err := s.GetRun(ctx, id)
	if err != nil {
		return RunDetail{}, err
	}
	want, err := json.Marshal(input.Graph)
	if err != nil {
		return RunDetail{}, err
	}
	got, err := json.Marshal(detail.Run.Graph)
	if err != nil {
		return RunDetail{}, err
	}
	if detail.Run.Source != RunSourceWeb || detail.Run.Execution == nil || detail.Run.FlowID != input.FlowID || string(got) != string(want) {
		return RunDetail{}, fmt.Errorf("%w: 此请求编号已用于其他画布", ErrConflict)
	}
	return detail, nil
}

func insertPlan(ctx context.Context, tx *sql.Tx, run Run) error {
	raw, err := json.Marshal(run.Execution)
	if err != nil {
		return err
	}
	var wake int64
	if run.Source == RunSourceWeb {
		wake = run.CreatedAt
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO flow_jobs(run_id,state,wake_at) VALUES (?,?,?)", run.ID, string(raw), wake); err != nil {
		return err
	}
	if run.Source != RunSourceSkill {
		return nil
	}
	step := run.Execution.Steps[0]
	var previousIdle string
	err = tx.QueryRowContext(ctx, `DELETE FROM flow_joins WHERE id=? AND expires>? AND error=''
		RETURNING json_extract(payload,'$.previousIdle')`, run.ID, time.Now().UnixMilli()).Scan(&previousIdle)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	// 同一输入即使已结束，也不能被延迟到达的接入请求重新登记。
	result, err := tx.ExecContext(ctx, `INSERT INTO flow_turns(id,run_id,node_id,session_id,message_id,phase)
		SELECT ?,?,?,?,?,'running' WHERE NOT EXISTS (SELECT 1 FROM flow_turns WHERE session_id=? AND message_id=?)
		ON CONFLICT(session_id) WHERE session_id<>'' AND phase IN ('reserved','starting','sending','running','unknown') DO NOTHING`,
		step.Turn, run.ID, step.NodeID, run.SessionID, step.MessageID, run.SessionID, step.MessageID)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return errors.New("当前会话已有受管轮次，请先核对运行状态")
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO flow_turn_boundaries(turn_id,previous_idle,delivery_confirmed) VALUES (?,?,1)`, step.Turn, previousIdle)
	return err
}

type joinRequest struct {
	ID      string
	Payload string
}

// 接入请求只能登记本地已有的对话，不能请求网关从代理接口启动本机命令。
func (s *Store) acceptJoins(ctx context.Context) error {
	// 已过期的请求不能再接入。保留一段时间供发起脚本取得明确结果。
	if _, err := s.db.ExecContext(ctx, `DELETE FROM flow_joins WHERE expires<?`, time.Now().Add(-time.Hour).UnixMilli()); err != nil {
		return err
	}
	joins, err := sqlitedb.QueryValues(ctx, s.db, func(row sqlitedb.Scanner) (joinRequest, error) {
		var r joinRequest
		err := row.Scan(&r.ID, &r.Payload)
		return r, err
	}, "SELECT id,payload FROM flow_joins WHERE error='' AND expires>? LIMIT 16", time.Now().UnixMilli())
	if err != nil {
		return err
	}
	for _, join := range joins {
		if err := s.join(ctx, join); err != nil {
			if _, writeErr := s.db.ExecContext(ctx, "UPDATE flow_joins SET error=? WHERE id=?", err.Error(), join.ID); writeErr != nil {
				return errors.Join(err, writeErr)
			}
		}
	}
	return nil
}

func (s *Store) join(ctx context.Context, join joinRequest) error {
	var input struct {
		CreateRunInput
		MessageID     string           `json:"messageId"`
		Script        string           `json:"script"`
		Followups     []nativeFollowup `json:"followups"`
		ImageHashes   []string         `json:"imageHashes"`
		MissingImages int              `json:"missingImages"`
	}
	if err := json.Unmarshal([]byte(join.Payload), &input); err != nil {
		return err
	}
	driver, err := s.resolve(ctx, input.Client)
	if err != nil {
		return err
	}
	input.SessionID, input.MessageID = strings.TrimSpace(input.SessionID), strings.TrimSpace(input.MessageID)
	input.Workspace, input.Model = strings.TrimSpace(input.Workspace), strings.TrimSpace(input.Model)
	if !nodeIDPattern.MatchString(join.ID) || input.SessionID == "" || input.MessageID == "" || input.Model == "" {
		return fmt.Errorf("%w: 缺少有效的会话、消息或模型信息", ErrInvalid)
	}
	if !driver.Accepts(input.Script) {
		return fmt.Errorf("%w: 未启用当前加载的编排 Skill 副本，请检查同名副本并重新加载", ErrInvalid)
	}
	input.Source, input.Graph, input.FlowID = RunSourceSkill, nil, ""
	step := Step{NodeID: "task-1", Agent: "agent-1", Client: input.Client, Workspace: input.Workspace,
		Model: input.Model, ThinkingLevel: input.ThinkingLevel, SessionID: input.SessionID, MessageID: input.MessageID,
		Turn: rand.Text(), Status: "running", Sent: true, Takeover: takeoverCommand(input.Client, input.SessionID)}
	plan, err := nativePlan(&input.CreateRunInput, step, input.Followups)
	if err != nil {
		return err
	}
	if len(input.ImageHashes) > 8 || input.MissingImages < 0 {
		return fmt.Errorf("%w: 原生图片数量无效", ErrInvalid)
	}
	first := &plan.Steps[0]
	index := slices.IndexFunc(input.Graph.Nodes, func(n FlowNode) bool { return n.ID == first.NodeID })
	if index < 0 {
		return fmt.Errorf("%w: 接入画布缺少首个任务", ErrInvalid)
	}
	node := &input.Graph.Nodes[index]
	first.MissingImages = input.MissingImages
	for _, digest := range input.ImageHashes {
		if !imageHash.MatchString(digest) {
			return fmt.Errorf("%w: 原生图片摘要无效", ErrInvalid)
		}
		id, err := s.importJoinImage(join.ID, digest)
		if err != nil {
			// 输入已在原生会话执行，单张预览失败只影响附件，保留缺失数量供监控与 Skill 提示。
			first.MissingImages++
			continue
		}
		node.Images = append(node.Images, id)
	}
	detail, err := s.createRun(ctx, input.CreateRunInput, join.ID, plan)
	if err != nil {
		return err
	}
	s.dispatch(operation{action: "observe", client: step.Client, request: TurnRequest{ID: step.Turn, Revision: detail.Run.UpdatedAt}})
	return nil
}
