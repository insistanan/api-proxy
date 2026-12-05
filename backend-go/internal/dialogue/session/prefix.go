package session

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/protocol/types"
)

// maxSessionParentDepth 限制父链解析深度；正常对话远小于此值，超出视为损坏。
const maxSessionParentDepth = 4096

// sessionQuerier 同时适用于 *sql.DB 与 *sql.Tx，读取路径与提交事务共用同一套解析逻辑。
type sessionQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// sessionRow 是 response_sessions 一行的元数据；正文按需从条目表或 messages_json 解析。
type sessionRow struct {
	ID           string
	Conversation string
	MessagesJSON string
	LastResponse string
	Created      int64
	Accessed     int64
	TotalTokens  int
	Vision       int
	Version      int64
	Format       int
	ParentID     string
	PrefixCount  int
	HeadHash     string
	HistoryHash  string
	MessageCount int
}

const sessionMetaQuery = `SELECT rs.id, rs.conversation_id, rs.messages_json, rs.last_response_id,
 rs.created_at, COALESCE(rsa.last_access_at, rs.last_access_at), rs.total_tokens, rs.has_vision_content,
 rs.version, rs.history_format, rs.parent_id, rs.prefix_count, rs.head_hash, rs.history_hash, rs.message_count
 FROM response_sessions rs LEFT JOIN response_session_access rsa ON rsa.session_id = rs.id `

func scanSessionRow(row *sql.Row) (*sessionRow, error) {
	var result sessionRow
	// 旧库升级前没有新增列时 initSchema 已补齐，这里的列始终存在。
	if err := row.Scan(&result.ID, &result.Conversation, &result.MessagesJSON, &result.LastResponse,
		&result.Created, &result.Accessed, &result.TotalTokens, &result.Vision, &result.Version, &result.Format,
		&result.ParentID, &result.PrefixCount, &result.HeadHash, &result.HistoryHash, &result.MessageCount); err != nil {
		return nil, err
	}
	return &result, nil
}

func loadSessionRow(ctx context.Context, q sessionQuerier, where string, args ...any) (*sessionRow, error) {
	row, err := scanSessionRow(q.QueryRowContext(ctx, sessionMetaQuery+where, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return row, err
}

// itemStringsFromSession 返回完整历史逐条编码后的 JSON，供比较与写入共用。
// 父链只在只读查询中展开；缺失父或序号不连续都显式报错，不返回半份历史。
func itemStringsFromSession(ctx context.Context, q sessionQuerier, row *sessionRow) ([]string, error) {
	return itemStringsFromRow(ctx, q, row, maxSessionParentDepth, map[string]bool{})
}

func itemStringsFromRow(ctx context.Context, q sessionQuerier, row *sessionRow, depth int, visited map[string]bool) ([]string, error) {
	if row == nil {
		return nil, fmt.Errorf("会话历史记录不存在")
	}
	if visited[row.ID] {
		return nil, fmt.Errorf("会话 %s 的父链存在循环", row.ID)
	}
	visited[row.ID] = true
	start := 0
	var prefix []string
	if row.ParentID != "" {
		if depth <= 0 {
			return nil, fmt.Errorf("会话 %s 的父链超过最大深度", row.ID)
		}
		if row.PrefixCount < 0 {
			return nil, fmt.Errorf("会话 %s 的共享前缀长度非法: %d", row.ID, row.PrefixCount)
		}
		parent, err := loadSessionRow(ctx, q, `WHERE rs.id=?`, row.ParentID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, fmt.Errorf("会话 %s 的父会话 %s 不存在", row.ID, row.ParentID)
		}
		prefix, err = itemStringsFromRow(ctx, q, parent, depth-1, visited)
		if err != nil {
			return nil, err
		}
		if row.PrefixCount > len(prefix) {
			return nil, fmt.Errorf("会话 %s 的共享前缀 %d 超过父会话历史长度 %d", row.ID, row.PrefixCount, len(prefix))
		}
		start = row.PrefixCount
		prefix = prefix[:start]
	}
	var own []string
	var err error
	if row.Format == historyFormatItems {
		own, err = loadOwnItems(ctx, q, row.ID, start)
	} else {
		if start != 0 {
			return nil, fmt.Errorf("旧格式会话 %s 不能作为共享前缀的子会话", row.ID)
		}
		own, err = legacyItems(row.MessagesJSON)
	}
	if err != nil {
		return nil, err
	}
	if prefix == nil {
		return own, nil
	}
	return append(prefix, own...), nil
}

func loadOwnItems(ctx context.Context, q sessionQuerier, sessionID string, start int) ([]string, error) {
	rows, err := q.QueryContext(ctx, `SELECT seq, item_json FROM response_session_items WHERE session_id=? ORDER BY seq`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []string{}
	for rows.Next() {
		var seq int
		var text string
		if err := rows.Scan(&seq, &text); err != nil {
			return nil, err
		}
		if seq != start+len(items) {
			return nil, fmt.Errorf("会话历史条目序号不连续: 期望 %d，实际 %d", start+len(items), seq)
		}
		items = append(items, text)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

// legacyItems 解码旧整份历史后再逐条编码，使比较与迁移走同一编码格式。
func legacyItems(messages string) ([]string, error) {
	decoded, err := decodeSessionHistory(messages)
	if err != nil {
		return nil, err
	}
	return encodeHistoryItems(decoded, 0)
}

func decodeItemStrings(items []string) ([]types.ResponsesItem, error) {
	result := make([]types.ResponsesItem, len(items))
	for index := range items {
		if err := json.Unmarshal([]byte(items[index]), &result[index]); err != nil {
			return nil, fmt.Errorf("解码会话历史第 %d 项失败: %w", index, err)
		}
	}
	return result, nil
}

// headHashOf 用首条目的编码做内容哈希；同一对话各轮的首条目相同，可用于找父候选。
func headHashOf(items []string) string {
	if len(items) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(items[0]))
	return hex.EncodeToString(sum[:])
}

// extendHistoryHash 逐条串联哈希：H_i = sha256(H_{i-1} || 条目 JSON)。
// 追加只依赖旧哈希与新增条目，不必重编码整份历史。
func extendHistoryHash(previous string, items []string) string {
	digest := previous
	for _, item := range items {
		sum := sha256.Sum256([]byte(digest + "\x00" + item))
		digest = hex.EncodeToString(sum[:])
	}
	return digest
}

// historyHashOf 返回整份历史（或前 limit 条）的串联哈希。
func historyHashOf(items []string, limit int) string {
	if limit < len(items) {
		items = items[:limit]
	}
	return extendHistoryHash("", items)
}

func commonPrefix(prefix, full []string) int {
	limit := len(prefix)
	if len(full) < limit {
		limit = len(full)
	}
	count := 0
	for count < limit && prefix[count] == full[count] {
		count++
	}
	return count
}

// chooseSessionParent 在同一对话内挑选最近创建且首条目相同的会话，返回可共享的前缀长度。
// 独立新会话的历史通常完整覆盖上一轮，先用历史哈希校验，避免逐层展开父链；
// 分支等覆盖关系不成立时再退回逐条比较。找不到公共前缀时返回根语义（空 ID、0 前缀）。
func chooseSessionParent(ctx context.Context, q sessionQuerier, conversationID, headHash string, full []string, excludeID, preferredID string) (string, int, error) {
	if conversationID == "" || headHash == "" || len(full) == 0 {
		return "", 0, nil
	}
	compare := func(id string, candidate *sessionRow) (string, int, bool, error) {
		if candidate.MessageCount <= len(full) && candidate.HistoryHash != "" &&
			historyHashOf(full, candidate.MessageCount) == candidate.HistoryHash {
			return id, candidate.MessageCount, true, nil
		}
		candidateItems, err := itemStringsFromSession(ctx, q, candidate)
		if err != nil {
			return "", 0, false, err
		}
		prefix := commonPrefix(candidateItems, full)
		if prefix == 0 {
			return "", 0, false, nil
		}
		return id, prefix, true, nil
	}
	tryCandidate := func(id string) (string, int, bool, error) {
		if id == "" || id == excludeID {
			return "", 0, false, nil
		}
		candidate, err := loadSessionRow(ctx, q, `WHERE rs.id=?`, id)
		if err != nil {
			return "", 0, false, err
		}
		if candidate == nil || candidate.HeadHash != headHash {
			return "", 0, false, nil
		}
		return compare(id, candidate)
	}
	if preferredID != "" {
		if id, prefix, ok, err := tryCandidate(preferredID); err != nil || ok {
			return id, prefix, err
		}
	}
	rows, err := q.QueryContext(ctx, `SELECT rs.id FROM response_sessions rs
		WHERE rs.conversation_id=? AND rs.head_hash=? AND rs.history_format=? AND rs.id<>?
		ORDER BY rs.created_at DESC, rs.id DESC LIMIT 1`, conversationID, headHash, historyFormatItems, excludeID)
	if err != nil {
		return "", 0, err
	}
	var candidateID string
	if rows.Next() {
		if err := rows.Scan(&candidateID); err != nil {
			rows.Close()
			return "", 0, err
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return "", 0, err
	}
	if candidateID == "" {
		return "", 0, nil
	}
	id, prefix, ok, err := tryCandidate(candidateID)
	if err != nil || !ok {
		return "", 0, err
	}
	return id, prefix, nil
}

// insertHistoryItems 只写入指定区间的条目，不删除任何旧行。
func insertHistoryItems(ctx context.Context, tx *sql.Tx, sessionID string, base int, items []string) error {
	if len(items) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO response_session_items(session_id,seq,item_json) VALUES (?,?,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for index, item := range items {
		if _, err := stmt.ExecContext(ctx, sessionID, base+index, item); err != nil {
			return err
		}
	}
	return nil
}

// sqlInIDs 生成 IN (...) 占位符，供批量查询使用。
func sqlInIDs(ids []string) (string, []any) {
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for index, id := range ids {
		placeholders[index] = "?"
		args[index] = id
	}
	return strings.Join(placeholders, ","), args
}

// detachChildren 把仍引用即将被重写或删除的父会话的直接子会话转为根：
// 复制父的共享前缀条目并清零 parent_id，避免父前缀变更或消失后子会话无法还原。
// 父子同时在删除集合内时由调用方排除，无需物化。
func detachChildren(ctx context.Context, tx *sql.Tx, parentIDs []string) error {
	if len(parentIDs) == 0 {
		return nil
	}
	placeholder, args := sqlInIDs(parentIDs)
	rows, err := tx.QueryContext(ctx, `SELECT id, parent_id, prefix_count FROM response_sessions
		WHERE parent_id IN (`+placeholder+`) AND id NOT IN (`+placeholder+`)`, append(append([]any{}, args...), args...)...)
	if err != nil {
		return err
	}
	type child struct {
		id, parentID string
		prefix       int
	}
	var children []child
	for rows.Next() {
		var current child
		if err := rows.Scan(&current.id, &current.parentID, &current.prefix); err != nil {
			rows.Close()
			return err
		}
		children = append(children, current)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, current := range children {
		if err := detachChild(ctx, tx, current.id, current.parentID, current.prefix); err != nil {
			return err
		}
	}
	return nil
}

// detachChildrenBeyond 只物化共享前缀会越过 base 的子会话：base 之后的父行即将被删除，
// 仍引用这些行的子会话必须先拿到自己的副本。
func detachChildrenBeyond(ctx context.Context, tx *sql.Tx, parentID string, base int) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, prefix_count FROM response_sessions WHERE parent_id=? AND prefix_count>?`, parentID, base)
	if err != nil {
		return err
	}
	type child struct {
		id     string
		prefix int
	}
	var children []child
	for rows.Next() {
		var current child
		if err := rows.Scan(&current.id, &current.prefix); err != nil {
			rows.Close()
			return err
		}
		children = append(children, current)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, current := range children {
		if err := detachChild(ctx, tx, current.id, parentID, current.prefix); err != nil {
			return err
		}
	}
	return nil
}

func detachChild(ctx context.Context, tx *sql.Tx, childID, parentID string, prefix int) error {
	parent, err := loadSessionRow(ctx, tx, `WHERE rs.id=?`, parentID)
	if err != nil {
		return err
	}
	if parent == nil {
		return fmt.Errorf("子会话 %s 的父会话 %s 不存在", childID, parentID)
	}
	parentItems, err := itemStringsFromSession(ctx, tx, parent)
	if err != nil {
		return err
	}
	if prefix < 0 || prefix > len(parentItems) {
		return fmt.Errorf("子会话 %s 的共享前缀 %d 超过父会话历史长度 %d", childID, prefix, len(parentItems))
	}
	if err := insertHistoryItems(ctx, tx, childID, 0, parentItems[:prefix]); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE response_sessions SET parent_id='', prefix_count=0 WHERE id=?`, childID); err != nil {
		return err
	}
	return nil
}
