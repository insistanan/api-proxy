package insights

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

var (
	ErrNotFound     = errors.New("记录不存在")
	ErrInvalidInput = errors.New("请求参数无效")
	ErrConflict     = errors.New("已有任务正在进行")
)

type Session struct {
	Key              string   `json:"key"`
	APIType          string   `json:"apiType"`
	ConversationID   string   `json:"conversationId"`
	ClientFamily     string   `json:"clientFamily"`
	Title            string   `json:"title"`
	FirstAt          int64    `json:"firstAt"`
	LastAt           int64    `json:"lastAt"`
	RequestCount     int      `json:"requestCount"`
	UserTurns        int      `json:"userTurns"`
	Incomplete       bool     `json:"incomplete"`
	IncompleteReason string   `json:"incompleteReason"`
	ContextResets    int      `json:"contextResets"`
	TopModel         string   `json:"topModel"`
	Models           []string `json:"models"`
	LocalRevision    string   `json:"-"`
	MemberKey        string   `json:"memberKey"`
	EndedAt          int64    `json:"endedAt"`
	HasReport        bool     `json:"hasReport"`
	ReportStale      bool     `json:"reportStale"`
}

type SessionDetail struct {
	Session Session `json:"session"`
	Turns   []Turn  `json:"turns"`
}

type SessionPage struct {
	Sessions   []Session `json:"sessions"`
	NextCursor string    `json:"nextCursor"`
}

type SessionQuery struct {
	Cursor, Search, Filter string
	Limit                  int
}

const sessionColumns = `s.session_key, s.api_type, s.conversation_id, s.client_family, s.title, s.first_at, s.last_at,
	s.request_count, s.user_turns, s.incomplete, s.incomplete_reason, s.context_resets, s.top_model, s.member_key, s.ended_at,
	EXISTS(SELECT 1 FROM review_reports r WHERE r.session_key=s.session_key), s.models_json, s.local_revision,
	EXISTS(SELECT 1 FROM review_reports r WHERE r.session_key=s.session_key AND (r.source_revision<>s.local_revision OR r.turns_covered<s.user_turns))`

func scanSession(row interface{ Scan(...any) error }) (Session, error) {
	var s Session
	var models string
	err := row.Scan(&s.Key, &s.APIType, &s.ConversationID, &s.ClientFamily, &s.Title, &s.FirstAt, &s.LastAt,
		&s.RequestCount, &s.UserTurns, &s.Incomplete, &s.IncompleteReason, &s.ContextResets, &s.TopModel, &s.MemberKey, &s.EndedAt, &s.HasReport, &models, &s.LocalRevision, &s.ReportStale)
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal([]byte(models), &s.Models); err != nil {
		return s, fmt.Errorf("读取会话模型失败: %w", err)
	}
	if s.TopModel != "" && !slices.Contains(s.Models, s.TopModel) {
		s.Models = append([]string{s.TopModel}, s.Models...)
	}
	return s, nil
}

func (s *Store) Sessions(ctx context.Context, query SessionQuery) (SessionPage, error) {
	page := SessionPage{Sessions: []Session{}}
	if query.Limit == 0 {
		query.Limit = 30
	}
	if query.Limit < 1 || query.Limit > 100 {
		return page, fmt.Errorf("%w: limit 必须为 1–100", ErrInvalidInput)
	}
	where, args := "s.subagent=0", []any{}
	if query.Search != "" {
		where += ` AND s.title LIKE ? ESCAPE '\'`
		escaped := strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(query.Search)
		args = append(args, "%"+escaped+"%")
	}
	switch query.Filter {
	case "", "all":
	case "unreviewed":
		where += ` AND NOT EXISTS(SELECT 1 FROM review_reports r WHERE r.session_key=s.session_key)`
	case "reviewed":
		where += ` AND EXISTS(SELECT 1 FROM review_reports r WHERE r.session_key=s.session_key)`
	case "incomplete":
		where += ` AND s.incomplete=1`
	default:
		return page, fmt.Errorf("%w: 无效的会话筛选", ErrInvalidInput)
	}
	if query.Cursor != "" {
		var cursor struct {
			At  int64  `json:"at"`
			Key string `json:"key"`
		}
		data, err := base64.RawURLEncoding.DecodeString(query.Cursor)
		if err != nil {
			return page, fmt.Errorf("%w: 无效的分页游标", ErrInvalidInput)
		}
		if err := json.Unmarshal(data, &cursor); err != nil || cursor.At < 0 || cursor.Key == "" {
			return page, fmt.Errorf("%w: 无效的分页游标", ErrInvalidInput)
		}
		where += ` AND (s.last_at<? OR (s.last_at=? AND s.session_key>?))`
		args = append(args, cursor.At, cursor.At, cursor.Key)
	}
	args = append(args, query.Limit+1)
	rows, err := s.db.QueryContext(ctx, `SELECT `+sessionColumns+` FROM sessions s WHERE `+where+` ORDER BY s.last_at DESC, s.session_key LIMIT ?`, args...)
	if err != nil {
		return page, err
	}
	if err := sqlitedb.VisitRows(rows, func(row sqlitedb.Scanner) error {
		item, err := scanSession(row)
		if err == nil {
			page.Sessions = append(page.Sessions, item)
		}
		return err
	}); err != nil {
		return page, err
	}
	if len(page.Sessions) > query.Limit {
		page.Sessions = page.Sessions[:query.Limit]
		last := page.Sessions[len(page.Sessions)-1]
		data, err := json.Marshal(struct {
			At  int64  `json:"at"`
			Key string `json:"key"`
		}{last.LastAt, last.Key})
		if err != nil {
			return page, err
		}
		page.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	}
	return page, nil
}

func (s *Store) HasSession(ctx context.Context, key string) (bool, error) {
	var exists int
	err := s.db.QueryRowContext(ctx, `SELECT 1 FROM sessions WHERE session_key=? AND subagent=0`, key).Scan(&exists)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) Session(ctx context.Context, key string, filtered bool) (SessionDetail, error) {
	return sqlitedb.TxResult(ctx, s.db, nil, "Insights", func(tx *sql.Tx) (SessionDetail, error) {
		session, err := scanSession(tx.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions s WHERE s.session_key=? AND s.subagent=0`, key))
		detail := SessionDetail{Session: session}
		if err == sql.ErrNoRows {
			return detail, ErrNotFound
		}
		if err != nil {
			return detail, err
		}
		detail.Turns, err = loadTurns(ctx, tx, key)
		if err != nil {
			return detail, err
		}
		if !filtered {
			for i := range detail.Turns {
				detail.Turns[i].Filtered = nil
			}
		}
		return detail, nil
	})
}
