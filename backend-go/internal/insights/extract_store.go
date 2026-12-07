package insights

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type ModelObservation struct {
	Kind, ChannelID, ChannelName, ResolvedModel, RequestedModel string
	Success                                                     bool
}

type ExtractedRequest struct {
	RequestID, SessionKey, APIType, ConversationID, ClientFamily string
	Title, AgentID, IncompleteReason                             string
	StartedAt                                                    int64
	Truncated                                                    bool
	Transcript                                                   Transcript
	Models                                                       []ModelObservation
}

// ApplyExtractBatch 只接受按日志复合位置排序的一批完成请求，素材和全局游标一起提交。
func (s *Store) ApplyExtractBatch(ctx context.Context, requests []ExtractedRequest, next ExtractCursor) error {
	if err := validateExtractCursor(next); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开始素材抽取事务失败: %w", err)
	}
	defer sqlitedb.Rollback(tx, "Insights")
	cursor, err := readExtractCursor(ctx, tx)
	if err != nil {
		return err
	}
	if cursorBefore(next, cursor) {
		return fmt.Errorf("抽取游标不能回退")
	}
	previous := ExtractCursor{}
	for _, request := range requests {
		position := ExtractCursor{StartedAt: request.StartedAt, RequestID: request.RequestID}
		if request.RequestID == "" || request.SessionKey == "" || request.StartedAt < 0 {
			return fmt.Errorf("抽取请求缺少会话、请求 ID 或有效时间")
		}
		if cursorBefore(position, previous) || cursorBefore(next, position) {
			return fmt.Errorf("抽取批次顺序或结束游标无效")
		}
		previous = position
		if !cursorBefore(cursor, position) {
			continue
		}
		if err := applyRequest(ctx, tx, request); err != nil {
			return fmt.Errorf("抽取请求 %s 失败: %w", request.RequestID, err)
		}
	}
	if err := saveExtractCursor(ctx, tx, next); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交素材抽取事务失败: %w", err)
	}
	return nil
}

func cursorBefore(left, right ExtractCursor) bool {
	return left.StartedAt < right.StartedAt || (left.StartedAt == right.StartedAt && left.RequestID < right.RequestID)
}

type sessionExtractionState struct {
	lastRequestAt    int64
	lastRequestID    string
	lastMessageCount int
	subagent         bool
	localKey         string
}

func applyRequest(ctx context.Context, tx *sql.Tx, request ExtractedRequest) error {
	if request.ConversationID != "" && request.AgentID == "" {
		var localKey string
		err := tx.QueryRowContext(ctx, `SELECT session_key FROM sessions WHERE conversation_id=? AND local_key<>'' AND subagent=0 AND (client_family=? OR ? IN ('','unknown')) AND (SELECT count(*) FROM sessions WHERE conversation_id=? AND local_key<>'')=1`, request.ConversationID, request.ClientFamily, request.ClientFamily, request.ConversationID).Scan(&localKey)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if err == nil {
			request.SessionKey = localKey
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sessions(session_key, api_type, conversation_id, client_family, title, first_at, last_at)
		VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(session_key) DO NOTHING`,
		request.SessionKey, request.APIType, request.ConversationID, request.ClientFamily, request.Title, request.StartedAt, request.StartedAt)
	if err != nil {
		return err
	}
	var state sessionExtractionState
	if err := tx.QueryRowContext(ctx, `SELECT last_request_at, last_request_id, last_message_count, subagent, local_key FROM sessions WHERE session_key=?`, request.SessionKey).
		Scan(&state.lastRequestAt, &state.lastRequestID, &state.lastMessageCount, &state.subagent, &state.localKey); err != nil {
		return err
	}
	if !cursorBefore(ExtractCursor{state.lastRequestAt, state.lastRequestID}, ExtractCursor{request.StartedAt, request.RequestID}) {
		return nil
	}
	subagent := state.subagent || request.AgentID != ""
	reset, incomplete, reason := false, false, ""
	if !subagent && state.localKey == "" {
		var err error
		reset, incomplete, reason, err = mergeRequestTurns(ctx, tx, request, state.lastMessageCount)
		if err != nil {
			return err
		}
	}
	if request.IncompleteReason != "" && state.localKey == "" {
		incomplete, reason = true, request.IncompleteReason
	}
	if err := recordModelObservations(ctx, tx, request); err != nil {
		return err
	}
	title := request.Title
	if title == "" && len(request.Transcript.Turns) > 0 {
		title = firstRunes(request.Transcript.Turns[0].UserText, 60)
	}
	_, err = tx.ExecContext(ctx, `UPDATE sessions SET
		request_count=request_count+1, last_at=MAX(last_at, ?), first_at=MIN(first_at, ?),
		last_request_at=?, last_request_id=?, last_message_count=?, ended_at=0,
		title=CASE WHEN title='' THEN ? ELSE title END, subagent=?,
		member_key=CASE WHEN ? THEN '' ELSE member_key END,
		context_resets=context_resets+?, incomplete=MAX(incomplete, ?),
		incomplete_reason=CASE WHEN ?<>'' AND (incomplete=0 OR incomplete_reason='') THEN ? ELSE incomplete_reason END,
		user_turns=(SELECT count(*) FROM turns WHERE session_key=?) WHERE session_key=?`,
		request.StartedAt, request.StartedAt, request.StartedAt, request.RequestID, request.Transcript.MessageCount,
		title, subagent, subagent, boolNumber(reset), incomplete, reason, reason, request.SessionKey, request.SessionKey)
	return err
}

func mergeRequestTurns(ctx context.Context, tx *sql.Tx, request ExtractedRequest, previousCount int) (bool, bool, string, error) {
	incoming := request.Transcript.Turns
	if len(incoming) == 0 {
		if request.Truncated {
			return false, true, "日志正文被截断，部分轮次缺失", nil
		}
		return false, false, "", nil
	}
	stored, err := loadTailTurns(ctx, tx, request.SessionKey, len(incoming))
	if err != nil {
		return false, false, "", err
	}
	overlap := longestOverlap(stored, incoming)
	reset, incomplete, reason := false, false, ""
	if len(stored) > 0 && len(incoming) > 0 && overlap == 0 {
		switch {
		case request.Truncated:
			// 截断既不算重置也不算改写，由下方统一标记为不完整。
		case request.Transcript.ContextReset || request.Transcript.MessageCount < previousCount:
			reset = true
		default:
			reason = "历史被改写"
		}
	}
	if request.Truncated {
		incomplete, reason = true, "日志正文被截断，部分轮次缺失"
	}
	for i := 0; i < overlap; i++ {
		old := stored[len(stored)-overlap+i]
		changed := false
		if utf8.RuneCountInString(incoming[i].AssistantText) > utf8.RuneCountInString(old.AssistantText) {
			old.AssistantText, changed = incoming[i].AssistantText, true
		}
		for _, name := range incoming[i].ToolNames {
			if !slices.Contains(old.ToolNames, name) {
				old.ToolNames, changed = append(old.ToolNames, name), true
			}
		}
		for _, filtered := range incoming[i].Filtered {
			if !slices.Contains(old.Filtered, filtered) {
				old.Filtered, changed = append(old.Filtered, filtered), true
			}
		}
		if len(incoming[i].Context) >= len(old.Context) && len(incoming[i].Context) > 0 {
			old.Context, old.OmittedEvents, changed = incoming[i].Context, incoming[i].OmittedEvents, true
		}
		if changed {
			if err := saveTurn(ctx, tx, request.SessionKey, old); err != nil {
				return false, false, "", err
			}
		}
	}
	lastNumber := 0
	if len(stored) > 0 {
		lastNumber = stored[len(stored)-1].Number
	}
	for _, turn := range incoming[overlap:] {
		lastNumber++
		turn.Number, turn.RequestID, turn.At = lastNumber, request.RequestID, request.StartedAt
		if err := saveTurn(ctx, tx, request.SessionKey, turn); err != nil {
			return false, false, "", err
		}
	}
	return reset, incomplete, reason, nil
}

func scanTurnRows(rows *sql.Rows, capacity int) ([]Turn, error) {
	turns := make([]Turn, 0, capacity)
	for rows.Next() {
		var turn Turn
		var tools, filtered, events string
		if err := rows.Scan(&turn.Number, &turn.RequestID, &turn.At, &turn.UserText, &turn.UserHash, &turn.AssistantText, &tools, &filtered, &events, &turn.OmittedEvents); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(tools), &turn.ToolNames); err != nil {
			return nil, fmt.Errorf("读取轮次工具名失败: %w", err)
		}
		if err := json.Unmarshal([]byte(filtered), &turn.Filtered); err != nil {
			return nil, fmt.Errorf("读取轮次过滤预览失败: %w", err)
		}
		if err := json.Unmarshal([]byte(events), &turn.Context); err != nil {
			return nil, fmt.Errorf("读取轮次上下文失败: %w", err)
		}
		turns = append(turns, turn)
	}
	return turns, rows.Err()
}

func loadTurns(ctx context.Context, tx *sql.Tx, key string) ([]Turn, error) {
	rows, err := tx.QueryContext(ctx, `SELECT turn_no, request_id, at, user_text, user_hash, assistant_text, tool_names_json, filtered_json, context_json, omitted_events FROM turns WHERE session_key=? ORDER BY turn_no`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTurnRows(rows, 0)
}

func loadTailTurns(ctx context.Context, tx *sql.Tx, key string, limit int) ([]Turn, error) {
	rows, err := tx.QueryContext(ctx, `SELECT turn_no, request_id, at, user_text, user_hash, assistant_text, tool_names_json, filtered_json, context_json, omitted_events FROM turns WHERE session_key=? ORDER BY turn_no DESC LIMIT ?`, key, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	turns, err := scanTurnRows(rows, limit)
	if err != nil {
		return nil, err
	}
	slices.Reverse(turns)
	return turns, nil
}

func saveTurn(ctx context.Context, tx *sql.Tx, key string, turn Turn) error {
	tools, err := json.Marshal(append([]string{}, turn.ToolNames...))
	if err != nil {
		return err
	}
	filtered, err := json.Marshal(append([]FilteredContent{}, turn.Filtered...))
	if err != nil {
		return err
	}
	events, err := json.Marshal(append([]ContextEvent{}, turn.Context...))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO turns(session_key, turn_no, request_id, at, user_text, user_hash, assistant_text, tool_names_json, filtered_json, context_json, omitted_events)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(session_key, turn_no) DO UPDATE SET
		user_text=excluded.user_text,user_hash=excluded.user_hash,at=excluded.at,
		assistant_text=excluded.assistant_text, tool_names_json=excluded.tool_names_json, filtered_json=excluded.filtered_json,
		context_json=excluded.context_json,omitted_events=excluded.omitted_events`,
		key, turn.Number, turn.RequestID, turn.At, turn.UserText, turn.UserHash, limitReply(turn.AssistantText), string(tools), string(filtered), string(events), turn.OmittedEvents)
	return err
}

func recordModelObservations(ctx context.Context, tx *sql.Tx, request ExtractedRequest) error {
	hasSuccess := false
	for _, model := range request.Models {
		if strings.TrimSpace(model.ResolvedModel) == "" || model.ChannelID == "" {
			return fmt.Errorf("请求模型观测缺少模型或渠道 ID")
		}
		if model.Success {
			hasSuccess = true
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO session_models(session_key, kind, channel_id, resolved_model, requested_model, channel_name, success, failure)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(session_key, kind, channel_id, resolved_model, requested_model)
			DO UPDATE SET channel_name=excluded.channel_name, success=success+excluded.success, failure=failure+excluded.failure`,
			request.SessionKey, model.Kind, model.ChannelID, model.ResolvedModel, model.RequestedModel, model.ChannelName, boolNumber(model.Success), boolNumber(!model.Success))
		if err != nil {
			return err
		}
	}
	if !hasSuccess {
		return nil
	}
	var top string
	err := tx.QueryRowContext(ctx, `SELECT resolved_model FROM session_models WHERE session_key=? GROUP BY resolved_model HAVING sum(success)>0 ORDER BY sum(success) DESC, resolved_model LIMIT 1`, request.SessionKey).Scan(&top)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	family, err := IdentifyModelFamily(top)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sessions SET top_model=?, member_key=?, models_json=(SELECT json_group_array(value) FROM (SELECT resolved_model AS value FROM session_models WHERE session_key=? AND success>0
		UNION SELECT value FROM json_each(sessions.models_json) WHERE sessions.local_key<>'')) WHERE session_key=?`, top, family.Key, request.SessionKey, request.SessionKey)
	return err
}

func boolNumber(value bool) int {
	if value {
		return 1
	}
	return 0
}
