package agentflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// WorkspaceKey 返回用于等价比较和摘要的规范工作区路径；Windows 下不区分盘符与路径大小写。
func WorkspaceKey(path string) string {
	cleaned := filepath.Clean(strings.TrimSpace(path))
	if runtime.GOOS == "windows" {
		return strings.ToLower(cleaned)
	}
	return cleaned
}

// SameWorkspace 判断两个绝对目录是否指向同一工作区。
func SameWorkspace(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		return false
	}
	return WorkspaceKey(a) == WorkspaceKey(b)
}

// LocalSource 来自本机通道绑定的原生读取方。业务 JSON 不允许指定来源事实。
type LocalSource struct {
	Client, Scope, Workspace string
	SessionID, MessageID     string
	PreviousIdle, Prompt     string
	Model, ThinkingLevel     string
	SelectedSkill            bool
	Policy                   RelayPolicy
	Capabilities             InstalledAgent
	ClientCapabilities       map[string]InstalledAgent
	LoadCapabilities         func(ctx context.Context, client string, models bool) (InstalledAgent, error)
	Images                   [][]byte
	MissingImages            int
}

const LocalProtocol = 1
const MaxLocalRequest = 512 << 10

type localEnvelope struct {
	Version int             `json:"version"`
	Action  string          `json:"action"`
	Lookup  bool            `json:"lookup,omitempty"`
	Body    json.RawMessage `json:"body"`
}

// LocalReceipt 返回登记、反馈及追加回执；上下文仅包含结构，不分发任务正文或凭据。
type LocalReceipt struct {
	Version          int          `json:"version"`
	Status           string       `json:"status"`
	RunID            string       `json:"runId"`
	Turn             string       `json:"turn"`
	RequestID        string       `json:"requestId,omitempty"`
	EventID          string       `json:"eventId,omitempty"`
	MissingImages    int          `json:"missingImages"`
	History          *HistoryPage `json:"history,omitempty"`
	Context          *RunContext  `json:"context,omitempty"`
	RegistrationOnly bool         `json:"registrationOnly,omitempty"`
}

type feedbackBody struct {
	RunID    string           `json:"runId"`
	TurnID   string           `json:"turn"`
	EventID  string           `json:"eventId"`
	Text     string           `json:"text,omitempty"`
	Decision *DecisionPayload `json:"decision,omitempty"`
}

func decodeLocal(raw []byte) (localEnvelope, error) {
	var req localEnvelope
	if len(raw) > MaxLocalRequest {
		return req, fmt.Errorf("%w: 编排请求超过 512 KiB", ErrInvalid)
	}
	if err := DecodeRequest(raw, &req); err != nil {
		return req, fmt.Errorf("%w: 本机编排请求格式无效", ErrInvalid)
	}
	if req.Version != LocalProtocol {
		return req, fmt.Errorf("%w: 请更新内置智能体编排技能", ErrInvalid)
	}
	return req, nil
}

func (e localEnvelope) feedback() (TurnFeedback, error) {
	var body feedbackBody
	if err := DecodeRequest(e.Body, &body); err != nil {
		return TurnFeedback{}, fmt.Errorf("%w: 反馈字段无效", ErrInvalid)
	}
	f := TurnFeedback{RunID: body.RunID, TurnID: body.TurnID, EventID: body.EventID, Kind: e.Action, Text: body.Text, Decision: body.Decision}
	return f, f.validate()
}

// HandleLocal 仅由已核对对端的本机请求处理器调用，不能挂到代理或管理 HTTP 路由。
func (s *Store) HandleLocal(ctx context.Context, source LocalSource, raw []byte) (LocalReceipt, error) {
	var empty LocalReceipt
	req, err := decodeLocal(raw)
	if err != nil {
		return empty, err
	}
	if !validIdentity(source.Client) || !validIdentity(source.Scope) || !validIdentity(source.SessionID) || !validIdentity(source.MessageID) {
		return empty, fmt.Errorf("%w: 未确认本机请求来源", ErrInvalid)
	}
	if !req.Lookup && s.scheduler.available() != nil {
		return empty, ErrRecovering
	}
	if req.Action == "history" {
		return s.history(ctx, source, req)
	}
	if req.Action == "context" || req.Action == "append" {
		return s.localPlan(ctx, source, req)
	}
	if req.Action == "connect" {
		var body connectRequest
		if err := DecodeRequest(req.Body, &body); err != nil || !nodeIDPattern.MatchString(body.ID) || len(body.ID) < 16 {
			return empty, fmt.Errorf("%w: 登记请求字段无效", ErrInvalid)
		}
		var receipt connectReceipt
		if req.Lookup {
			receipt, err = s.lookupConnect(ctx, source, body)
		} else {
			receipt, err = s.connect(ctx, source, body)
		}
		if err != nil {
			return empty, err
		}
		return registrationReceipt(body, receipt), nil
	}
	f, err := req.feedback()
	if err != nil {
		return empty, err
	}
	if req.Lookup {
		err = s.lookupFeedback(ctx, source, f)
	} else {
		_, err = s.feedback(ctx, source, f)
	}
	if err != nil {
		return empty, err
	}
	return LocalReceipt{Version: LocalProtocol, Status: "accepted", RunID: f.RunID, Turn: f.TurnID, EventID: f.EventID}, nil
}

func registrationFor(source nativeInput, req connectRequest) (registration, error) {
	identity, err := digestOf([]string{source.Client, source.Scope, source.SessionID, source.MessageID})
	if err != nil {
		return registration{}, err
	}
	values := []any{source.Prompt, WorkspaceKey(source.Workspace), source.Model, source.ThinkingLevel, source.PreviousIdle, req.Title, req.Plan}
	if req.Handoff != nil {
		values = append(values, req.Handoff)
	}
	if req.RunID != "" || req.NewRun {
		values = append(values, req.RunID, req.NewRun)
	}
	digest, err := digestOf(values)
	if err != nil {
		return registration{}, err
	}
	return registration{identity, digest, source.PreviousIdle}, nil
}

func (s *Store) lookupConnect(ctx context.Context, source nativeInput, req connectRequest) (connectReceipt, error) {
	if strings.HasPrefix(source.MessageID, managedMessagePrefix) && (req.Plan != nil || req.Handoff != nil) {
		return connectReceipt{}, ErrInvalid
	}
	reg, err := registrationFor(source, req)
	if err != nil {
		return connectReceipt{}, err
	}
	return s.registration(ctx, req.ID, reg)
}

// LookupRegistration 只读已登记的那条消息。即使客户端离线或已经换轮，也不借用最新输入。
// 返回的来源只用于重建本机反馈凭据，不返回任务正文或计划。
func (s *Store) LookupRegistration(ctx context.Context, client, session, workspace string, raw []byte) (LocalReceipt, LocalSource, error) {
	var empty LocalReceipt
	req, err := decodeLocal(raw)
	if err != nil {
		return empty, LocalSource{}, err
	}
	var body connectRequest
	if !req.Lookup || req.Action != "connect" || DecodeRequest(req.Body, &body) != nil || !nodeIDPattern.MatchString(body.ID) || len(body.ID) < 16 {
		return empty, LocalSource{}, ErrInvalid
	}
	source := LocalSource{Client: client, SessionID: session, Workspace: workspace}
	err = s.db.QueryRowContext(ctx, `SELECT t.scope,t.message_id,t.input,t.model,t.thinking_level,b.previous_idle
		FROM flow_registrations r JOIN flow_turns t ON t.id=r.turn_id AND t.run_id=r.run_id
		JOIN flow_turn_boundaries b ON b.turn_id=t.id
		WHERE r.request_id=? AND t.client=? AND t.native_session=? AND t.delivered=1 AND b.delivery_confirmed=1`,
		body.ID, client, session).Scan(&source.Scope, &source.MessageID, &source.Prompt, &source.Model, &source.ThinkingLevel, &source.PreviousIdle)
	if errors.Is(err, sql.ErrNoRows) {
		return empty, LocalSource{}, ErrNotFound
	}
	if err != nil {
		return empty, LocalSource{}, err
	}
	receipt, err := s.lookupConnect(ctx, source, body)
	if err != nil {
		return empty, LocalSource{}, err
	}
	return registrationReceipt(body, receipt), LocalSource{Client: client, SessionID: session,
		Workspace: workspace, Scope: source.Scope, MessageID: source.MessageID}, nil
}

func registrationReceipt(body connectRequest, receipt connectReceipt) LocalReceipt {
	return LocalReceipt{Version: LocalProtocol, Status: "registered", RunID: receipt.RunID, Turn: receipt.Turn,
		RequestID: body.ID, MissingImages: receipt.MissingImages, RegistrationOnly: body.Plan != nil && body.Plan.RegistrationOnly || body.Handoff != nil && body.Handoff.RegistrationOnly}
}

func (s *Store) lookupFeedback(ctx context.Context, source nativeInput, f TurnFeedback) error {
	var stored string
	err := s.db.QueryRowContext(ctx, `SELECT f.digest FROM flow_feedback f JOIN flow_turns t ON t.id=f.turn_id AND t.run_id=f.run_id
		WHERE f.event_id=? AND f.run_id=? AND f.turn_id=? AND t.client=? AND t.scope=? AND t.native_session=? AND t.message_id=?`,
		f.EventID, f.RunID, f.TurnID, source.Client, source.Scope, source.SessionID, source.MessageID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	digest, err := digestOf(f)
	if err != nil {
		return err
	}
	if digest != stored {
		return fmt.Errorf("%w: 反馈内容与已确认记录不符", ErrConflict)
	}
	return nil
}
