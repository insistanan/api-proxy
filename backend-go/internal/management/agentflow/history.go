package agentflow

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// SetHistoryPolicy 在启动调度前注入管理设置的实时读取器。未装配时仅能读直接交付。
func (s *Store) SetHistoryPolicy(enabled func() bool) { s.historyEnabled = enabled }

// HistoryBoundary 只能由已完成轮次构造。原会话锁定首次用户输入，实施会话锁定交付轮次的结束证据。
type HistoryBoundary struct {
	SessionID, Workspace, MessageID, EndIdle string
}

type historyReader interface {
	ReadHistory(context.Context, HistoryBoundary, func(role, text string) bool) error
}

type historyRequest struct {
	RunID   string        `json:"runId"`
	Turn    string        `json:"turn"`
	Source  string        `json:"source"`
	Mode    string        `json:"mode"`
	Keyword string        `json:"keyword,omitempty"`
	Limit   int           `json:"limit,omitempty"`
	Cursor  HistoryCursor `json:"cursor,omitempty"`
}

// HistoryCursor 只表示从已验证上界逆序看到的可见消息序号和 UTF-8 字节位置。
type HistoryCursor struct {
	Position int `json:"position"`
	Offset   int `json:"offset"`
}

type HistoryItem struct {
	HistoryCursor
	Role string `json:"role"`
	Text string `json:"text"`
}

type HistoryPage struct {
	Source string         `json:"source"`
	Mode   string         `json:"mode"`
	Items  []HistoryItem  `json:"items"`
	Cursor *HistoryCursor `json:"cursor,omitempty"`
	Done   bool           `json:"done"`
}

func (q historyRequest) valid() bool {
	if !validIdentity(q.RunID) || !validIdentity(q.Turn) || !nodeIDPattern.MatchString(q.Source) || q.Limit < 0 || q.Limit > 20 ||
		q.Cursor.Position < 0 || q.Cursor.Position > 2048 || q.Cursor.Offset < 0 || q.Cursor.Offset > 16<<20 {
		return false
	}
	switch q.Mode {
	case "delivery":
		return q.Keyword == "" && q.Cursor.Position == 0
	case "users", "page":
		return q.Keyword == ""
	case "search":
		return strings.TrimSpace(q.Keyword) != "" && len(q.Keyword) <= 256 && !strings.ContainsRune(q.Keyword, 0)
	default:
		return false
	}
}

type historyGrant struct {
	boundary                HistoryBoundary
	client, scope, delivery string
}

// 每次读取前后重新核对当前轮次。回执文件、请求的逻辑名称和游标都不能代替授权。
func (s *Store) historyGrant(ctx context.Context, src LocalSource, q historyRequest) (historyGrant, error) {
	return sqlitedb.ReadSnapshot(ctx, s.db, "AgentFlow", historyGrant{}, func(tx *sql.Tx) (historyGrant, error) {
		return s.readHistoryGrant(ctx, tx, src, q)
	})
}

func (s *Store) readHistoryGrant(ctx context.Context, tx *sql.Tx, src LocalSource, q historyRequest) (historyGrant, error) {
	var grant historyGrant
	var node string
	err := tx.QueryRowContext(ctx, `SELECT t.node_id FROM flow_turns t
  JOIN agent_flow_runs r ON r.id=t.run_id AND r.completed_at=0
  JOIN flow_registrations g ON g.turn_id=t.id AND g.run_id=t.run_id
  JOIN flow_turn_boundaries b ON b.turn_id=t.id
  WHERE t.run_id=? AND t.id=? AND t.client=? AND t.scope=? AND t.native_session=? AND t.message_id=?
   AND t.ended=0 AND t.failed=0 AND t.delivered=1 AND b.delivery_confirmed=1 AND t.phase=?`,
		q.RunID, q.Turn, src.Client, src.Scope, src.SessionID, src.MessageID, TurnDelivered).Scan(&node)
	if errors.Is(err, sql.ErrNoRows) {
		return grant, fmt.Errorf("%w: 请先登记当前轮次", ErrConflict)
	}
	if err != nil {
		return grant, err
	}
	e, err := loadExecution(ctx, tx, q.RunID)
	if err != nil {
		return grant, err
	}
	active := e.step(node)
	if e.Control != "" || active == nil || !active.InFlight || active.Status != RunStatusRunning || active.Phase != TurnDelivered ||
		active.Turn != q.Turn || active.MessageID != src.MessageID || active.Intent != "" || active.Delivery != "" {
		return grant, fmt.Errorf("%w: 当前轮次不可读取该来源", ErrConflict)
	}
	caller := e.session(active.SessionKey)
	if caller.Client != src.Client || caller.Scope != src.Scope || caller.NativeID != src.SessionID || !SameWorkspace(caller.Workspace, src.Workspace) {
		return grant, ErrConflict
	}
	spec := e.taskSpec(node)
	dep := e.step(q.Source)
	if !spec.BriefMode || !slices.Contains(spec.Needs, q.Source) || dep == nil || dep.Status != RunStatusCompleted || dep.Delivery == "" || !e.taskSpec(q.Source).BriefMode {
		return grant, fmt.Errorf("%w: 仅支持按需接力的直接上游", ErrInvalid)
	}
	session := e.session(dep.SessionKey)
	if !SameWorkspace(session.Workspace, src.Workspace) || session.NativeID == "" || session.Scope == "" {
		return grant, ErrConflict
	}
	grant.delivery = dep.Delivery
	if q.Mode == "delivery" {
		return grant, nil
	}
	if s.historyEnabled == nil || !s.historyEnabled() {
		return historyGrant{}, fmt.Errorf("%w: 接力文字历史共享未开启，请使用直接交付或请用户补充", ErrInvalid)
	}
	grant.client, grant.scope = session.Client, session.Scope
	if session.Client != "opencode" {
		return historyGrant{}, fmt.Errorf("%w: 此来源不支持原生历史，可读取 delivery", ErrInvalid)
	}
	b := HistoryBoundary{SessionID: session.NativeID, Workspace: session.Workspace}
	err = tx.QueryRowContext(ctx, `SELECT t.message_id,t.end_idle FROM flow_turns t JOIN flow_turn_boundaries b ON b.turn_id=t.id
  WHERE t.run_id=? AND t.id=? AND t.node_id=? AND t.session_key=? AND t.client=? AND t.scope=? AND t.native_session=? AND t.message_id=?
   AND t.ended=1 AND t.end_outcome=? AND t.delivered=1 AND b.delivery_confirmed=1 AND t.end_idle=b.end_idle AND t.end_idle<>''`,
		q.RunID, dep.Turn, dep.NodeID, dep.SessionKey, session.Client, session.Scope, session.NativeID, dep.MessageID, OutcomeSucceeded).Scan(&b.MessageID, &b.EndIdle)
	if errors.Is(err, sql.ErrNoRows) {
		return historyGrant{}, fmt.Errorf("%w: 缺少上游轮次边界", ErrConflict)
	}
	if err != nil {
		return historyGrant{}, err
	}
	if dep.SessionKey == e.Plan.Origin {
		auth := e.Plan.Authorization
		if auth.InputSessionID != session.NativeID || !validIdentity(auth.InputMessageID) {
			return historyGrant{}, ErrConflict
		}
		b.MessageID, b.EndIdle = auth.InputMessageID, ""
	}
	grant.boundary = b
	return grant, nil
}

func (s *Store) history(ctx context.Context, src LocalSource, req localEnvelope) (LocalReceipt, error) {
	var q historyRequest
	var empty LocalReceipt
	if req.Lookup || DecodeRequest(req.Body, &q) != nil || !q.valid() {
		return empty, fmt.Errorf("%w: 历史读取参数无效", ErrInvalid)
	}
	grant, err := s.historyGrant(ctx, src, q)
	if err != nil {
		return empty, err
	}
	if q.Limit == 0 {
		q.Limit = 5
	}
	page := HistoryPage{Source: q.Source, Mode: q.Mode, Items: []HistoryItem{}}
	pos, remaining := 0, 12<<10
	invalid := false
	visit := func(role, text string) bool {
		if text == "" {
			return true
		}
		index := pos
		pos++
		if index < q.Cursor.Position || q.Mode == "users" && role != "user" || q.Mode == "search" && !strings.Contains(text, q.Keyword) {
			return true
		}
		start := 0
		if index == q.Cursor.Position {
			start = q.Cursor.Offset
		}
		if start >= len(text) || !utf8.RuneStart(text[start]) {
			invalid = true
			return false
		}
		if len(page.Items) >= q.Limit || remaining < utf8.UTFMax {
			page.Cursor = &HistoryCursor{index, start}
			return false
		}
		end := min(len(text), start+remaining)
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		page.Items = append(page.Items, HistoryItem{HistoryCursor{index, start}, role, strings.Clone(text[start:end])})
		remaining -= end - start
		if end < len(text) {
			page.Cursor = &HistoryCursor{index, end}
			return false
		}
		return true
	}
	if q.Mode == "delivery" {
		visit("assistant", grant.delivery)
	} else {
		driver, err := s.driver(ctx, grant.client, grant.scope)
		if err != nil {
			return empty, fmt.Errorf("%w: 历史来源不可用或客户端实例已变化", ErrConflict)
		}
		reader, ok := driver.(historyReader)
		if !ok {
			return empty, fmt.Errorf("%w: 驱动不支持原生历史", ErrInvalid)
		}
		if err := reader.ReadHistory(ctx, grant.boundary, visit); err != nil {
			return empty, err
		}
	}
	if invalid || pos <= q.Cursor.Position && q.Cursor != (HistoryCursor{}) {
		return empty, fmt.Errorf("%w: 历史位置不存在或已变化", ErrInvalid)
	}
	current, err := s.historyGrant(ctx, src, q)
	if err != nil {
		return empty, err
	}
	if current != grant {
		return empty, ErrConflict
	}
	page.Done = page.Cursor == nil
	return LocalReceipt{Version: LocalProtocol, Status: "history", RunID: q.RunID, Turn: q.Turn, History: &page}, nil
}
