package agentflow

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// LaunchInput 使用本次启动的独立画布快照，不要求覆盖模板。
type LaunchInput struct {
	ID     string    `json:"id"`
	FlowID string    `json:"flowId"`
	Graph  FlowInput `json:"graph"`
}

// Launch 在执行第一个外部操作前提交整张画布、绑定和运行标识。
func (s *Store) Launch(ctx context.Context, input LaunchInput, agents []InstalledAgent) (RunDetail, error) {
	if !nodeIDPattern.MatchString(input.ID) || len(input.ID) < 16 {
		return RunDetail{}, fmt.Errorf("%w: 无效的启动请求", ErrInvalid)
	}
	id := "web-" + input.ID
	input.FlowID = strings.TrimSpace(input.FlowID)
	if err := input.Graph.validate(); err != nil {
		return RunDetail{}, err
	}
	if previous, err := s.matchLaunch(ctx, id, input); !errors.Is(err, ErrNotFound) {
		return previous, err
	}
	plan, err := compileCanvasPlan(input.Graph, agents)
	if err != nil {
		return RunDetail{}, err
	}
	if err := s.admit(ctx, plan); err != nil {
		return RunDetail{}, err
	}
	if err := s.checkImages(input.Graph); err != nil {
		return RunDetail{}, err
	}
	first := plan.Steps[0]
	detail, err := s.createRun(ctx, CreateRunInput{
		FlowID: input.FlowID, Title: input.Graph.Name, Source: RunSourceWeb, Graph: &input.Graph,
		Client: first.Client, Workspace: first.Workspace, Model: first.Model, ThinkingLevel: first.ThinkingLevel,
	}, id, plan, nil)
	if errors.Is(err, ErrConflict) {
		previous, matchErr := s.matchLaunch(ctx, id, input)
		if errors.Is(matchErr, ErrNotFound) {
			return RunDetail{}, fmt.Errorf("%w: 此次运行已删除或当前无法启动，请核对记录", ErrConflict)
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
	if detail.Run.Source != RunSourceWeb || detail.Run.Execution == nil || detail.Run.FlowID != input.FlowID || !slices.Equal(got, want) {
		return RunDetail{}, fmt.Errorf("%w: 此请求编号已用于其他画布", ErrConflict)
	}
	return detail, nil
}

func (s *Store) admit(ctx context.Context, plan *Execution) error {
	if err := s.scheduler.available(); err != nil {
		return err
	}
	if s.gate == nil {
		return fmt.Errorf("%w: 无法核对编排技能", ErrInvalid)
	}
	scopes := make(map[string]string)
	for _, session := range plan.Sessions {
		if scopes[session.Client] == "" {
			driver, err := s.driver(ctx, session.Client, "")
			if err != nil {
				return fmt.Errorf("%w: %w", ErrInvalid, err)
			}
			if err := s.gate(ctx, session.Client); err != nil {
				return fmt.Errorf("%w: %w", ErrInvalid, err)
			}
			scopes[session.Client] = driver.Scope()
		}
		session.Scope = scopes[session.Client]
	}
	return nil
}

// nativeInput 只能由本机原生读取方产生，不能从 Skill 的 JSON 解码。
type nativeInput = LocalSource

type connectRequest struct {
	ID      string          `json:"id"`
	Title   string          `json:"title"`
	Handoff *handoff        `json:"handoff,omitempty"`
	Plan    *nativeProposal `json:"plan,omitempty"`
	RunID   string          `json:"runId,omitempty"`
	NewRun  bool            `json:"newRun,omitempty"`
}

type connectReceipt struct {
	RunID         string `json:"runId"`
	Turn          string `json:"turn"`
	MissingImages int    `json:"missingImages"`
}

type registration struct {
	identity, digest, previousIdle string
}

const managedMessagePrefix = "msg_apxf_"

// connect 只接收已核验的活动输入。网关消息即使记录缺失也不能重新解释为主动接入。
func (s *Store) connect(ctx context.Context, source nativeInput, req connectRequest) (connectReceipt, error) {
	if !nodeIDPattern.MatchString(req.ID) || len(req.ID) < 16 || source.Scope == "" || source.MissingImages < 0 ||
		!validIdentity(source.SessionID) || !validIdentity(source.MessageID) {
		return connectReceipt{}, fmt.Errorf("%w: 缺少有效的请求、会话或消息标识", ErrInvalid)
	}
	managed := strings.HasPrefix(source.MessageID, managedMessagePrefix)
	if req.Handoff != nil && (req.Plan != nil || req.RunID != "") {
		return connectReceipt{}, fmt.Errorf("%w: handoff 不能与 plan 或 runId 同时指定", ErrInvalid)
	}
	if managed && (req.Handoff != nil || req.Plan != nil || req.NewRun) || req.RunID != "" && req.NewRun {
		return connectReceipt{}, fmt.Errorf("%w: 已有轮次不能同时新建运行或替换计划", ErrInvalid)
	}
	// 同一条输入的登记摘要沿用已保存的起始配置和边界，人工换模不改变请求身份。
	var storedRun, model, level, previous string
	err := s.db.QueryRowContext(ctx, `SELECT t.run_id,t.model,t.thinking_level,b.previous_idle FROM flow_turns t
		JOIN flow_turn_boundaries b ON b.turn_id=t.id WHERE t.client=? AND t.scope=? AND t.native_session=? AND t.message_id=?`,
		source.Client, source.Scope, source.SessionID, source.MessageID).Scan(&storedRun, &model, &level, &previous)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return connectReceipt{}, err
	}
	if storedRun != "" && req.RunID != "" && storedRun != req.RunID {
		return connectReceipt{}, fmt.Errorf("%w: 未找到匹配的受管轮次", ErrConflict)
	}
	if storedRun != "" {
		source.Model, source.ThinkingLevel, source.PreviousIdle = model, level, previous
	}
	reg, err := registrationFor(source, req)
	if err != nil {
		return connectReceipt{}, err
	}
	if prior, err := s.registration(ctx, req.ID, reg); !errors.Is(err, ErrNotFound) {
		return prior, err
	}
	var receipt connectReceipt
	if managed {
		receipt, err = s.reconnect(ctx, source, req.ID, reg)
	} else if !req.NewRun {
		receipt, err = s.continueNative(ctx, source, req, reg)
		if errors.Is(err, ErrNotFound) && req.RunID == "" {
			receipt, err = s.registerOrigin(ctx, source, req, reg)
		}
	} else {
		receipt, err = s.registerOrigin(ctx, source, req, reg)
	}
	if errors.Is(err, ErrConflict) {
		if prior, readErr := s.registration(ctx, req.ID, reg); !errors.Is(readErr, ErrNotFound) {
			return prior, readErr
		}
	}
	return receipt, err
}

func (s *Store) registerOrigin(ctx context.Context, source nativeInput, req connectRequest, reg registration) (connectReceipt, error) {
	if req.NewRun && !source.SelectedSkill && !explicitRelay(source.Prompt) {
		return connectReceipt{}, fmt.Errorf("%w: 新建独立编排请明确选择编排技能", ErrInvalid)
	}
	id, turnID := "skill-"+req.ID, rand.Text()
	if req.Handoff != nil {
		proposal, err := req.Handoff.proposal(source)
		if err != nil {
			return connectReceipt{}, err
		}
		req.Plan = proposal
	}
	plan, err := compileNativePlan(ctx, source, req.Title, turnID, req.Plan)
	if err != nil {
		return connectReceipt{}, err
	}
	if err := s.admit(ctx, plan); err != nil {
		return connectReceipt{}, err
	}
	if plan.session(plan.Plan.Origin).Scope != source.Scope {
		return connectReceipt{}, fmt.Errorf("%w: 来源客户端实例已变化", ErrConflict)
	}
	if req.Handoff != nil {
		for i := range plan.Plan.Tasks {
			plan.Plan.Tasks[i].BriefMode = true
		}
	}
	images, missing := s.nativePreviews(source.Images)
	plan.Steps[0].MissingImages = missing + source.MissingImages
	plan.Plan.Tasks[0].Images = images
	if req.Plan != nil && source.Policy.ShareImages {
		for i, task := range req.Plan.Tasks {
			if task.UseOriginImages {
				plan.Plan.Tasks[i].Images = slices.Clone(images)
				plan.Steps[i].MissingImages = plan.Steps[0].MissingImages
			}
		}
	}
	plan.ConfirmedDigest, err = digestOf(plan.Plan)
	if err != nil {
		return connectReceipt{}, err
	}
	_, err = s.createRun(ctx, CreateRunInput{Title: req.Title, Source: RunSourceSkill, Client: source.Client,
		Workspace: filepath.Clean(source.Workspace), SessionID: source.SessionID, Model: source.Model, ThinkingLevel: source.ThinkingLevel,
		Prompt: source.Prompt}, id, plan, &reg)
	if err != nil {
		return connectReceipt{}, err
	}
	return connectReceipt{id, turnID, plan.Steps[0].MissingImages}, nil
}

func (s *Store) registration(ctx context.Context, id string, reg registration) (connectReceipt, error) {
	var prior connectReceipt
	var digest, identity, requestID string
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT r.run_id,r.turn_id,r.missing_images,r.digest,r.identity,r.request_id,t.id IS NOT NULL
		FROM flow_registrations r LEFT JOIN flow_turns t ON t.id=r.turn_id AND t.run_id=r.run_id
		WHERE r.request_id=? OR r.identity=? ORDER BY r.request_id=? DESC LIMIT 1`, id, reg.identity, id).
		Scan(&prior.RunID, &prior.Turn, &prior.MissingImages, &digest, &identity, &requestID, &exists)
	if errors.Is(err, sql.ErrNoRows) {
		return connectReceipt{}, ErrNotFound
	}
	if err != nil {
		return connectReceipt{}, err
	}
	if !exists || reg.digest != digest || reg.identity != identity || requestID != id {
		return connectReceipt{}, fmt.Errorf("%w: 请求编号或原生输入已登记，请核对原登记回执", ErrConflict)
	}
	return prior, nil
}

func (s *Store) reconnect(ctx context.Context, source nativeInput, requestID string, reg registration) (connectReceipt, error) {
	var receipt connectReceipt
	err := s.db.QueryRowContext(ctx, `SELECT run_id,id FROM flow_turns WHERE client=? AND scope=? AND native_session=? AND message_id=?`,
		source.Client, source.Scope, source.SessionID, source.MessageID).Scan(&receipt.RunID, &receipt.Turn)
	if errors.Is(err, sql.ErrNoRows) {
		return connectReceipt{}, ErrNotFound
	}
	if err != nil {
		return connectReceipt{}, err
	}
	_, err = s.mutateRun(ctx, receipt.RunID, func(ctx context.Context, tx *sql.Tx, u *update) (bool, error) {
		turn, err := loadTurnTx(ctx, tx, receipt.Turn)
		if err != nil {
			return false, err
		}
		step, err := u.target(turn)
		if err != nil {
			return false, ErrConflict
		}
		boundary, err := loadBoundaryTx(ctx, tx, turn.ID)
		if err != nil {
			return false, err
		}
		if turn.Ended || !slices.Contains([]string{TurnSending, TurnQueued, TurnDelivered, TurnUnknown}, turn.Phase) ||
			boundary.PreviousIdle != source.PreviousIdle ||
			!SameWorkspace(step.Workspace, source.Workspace) || turn.Input != source.Prompt {
			return false, ErrConflict
		}
		if err := insertRegistration(ctx, tx, requestID, reg, receipt); err != nil {
			return false, err
		}
		if turn.Delivered {
			return false, nil
		}
		turn.Phase, turn.Delivered, turn.ObserveAt, turn.Reason = TurnDelivered, true, 0, ""
		return true, u.record(ctx, tx, turn)
	})
	if err != nil {
		return connectReceipt{}, err
	}
	return receipt, nil
}

func insertRegistration(ctx context.Context, tx *sql.Tx, requestID string, reg registration, receipt connectReceipt) error {
	res, err := tx.ExecContext(ctx, `INSERT INTO flow_registrations(request_id,run_id,identity,digest,turn_id,missing_images)
		VALUES (?,?,?,?,?,?) ON CONFLICT DO NOTHING`, requestID, receipt.RunID, reg.identity, reg.digest, receipt.Turn, receipt.MissingImages)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return ErrConflict
	}
	return nil
}

func insertPlan(ctx context.Context, tx *sql.Tx, run Run, reg *registration) error {
	raw, err := json.Marshal(run.Execution)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO flow_jobs(run_id,state,wake_at,revision,task_count,done_count)
		VALUES (?,?,?,?,?,0)`, run.ID, string(raw), run.CreatedAt, run.Revision, len(run.Execution.Steps)); err != nil {
		return err
	}
	if reg == nil {
		return nil
	}
	step := run.Execution.Steps[0]
	session := run.Execution.session(step.SessionKey)
	var archived bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM flow_archived_inputs
		WHERE client=? AND session_id=? AND message_id=?)`, step.Client, session.NativeID, step.MessageID).Scan(&archived); err != nil {
		return err
	}
	if archived {
		return fmt.Errorf("%w: 此原生输入已归档，请从新消息接入", ErrConflict)
	}
	receipt := connectReceipt{run.ID, step.Turn, step.MissingImages}
	if err := insertRegistration(ctx, tx, strings.TrimPrefix(run.ID, "skill-"), *reg, receipt); err != nil {
		return err
	}
	return insertTurnTx(ctx, tx, &turnRecord{
		ID: step.Turn, RunID: run.ID, NodeID: step.NodeID, SessionKey: session.ID, Client: step.Client, Scope: session.Scope,
		NativeSession: session.NativeID, MessageID: step.MessageID, Phase: TurnDelivered, Delivered: true, Delivery: step.Delivery,
		InputKind: "origin", Input: run.Prompt, Model: step.Model, ThinkingLevel: step.ThinkingLevel, CreatedAt: run.CreatedAt, UpdatedAt: run.CreatedAt,
	}, reg.previousIdle)
}
