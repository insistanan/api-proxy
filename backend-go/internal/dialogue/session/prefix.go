package session

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"

	"insistanan/api-proxy/internal/protocol/types"
)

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

// errCorruptHistory 标记持久化历史本身损坏（父链断开、序号或条数不符），区别于 SQL 读写错误。
var errCorruptHistory = errors.New("会话历史已损坏")

func corruptHistory(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errCorruptHistory, fmt.Sprintf(format, args...))
}

// itemStringsFromSession 返回完整历史逐条编码后的 JSON，供比较与写入共用。
// 父链只在只读查询中展开；缺失父或序号不连续都显式报错，不返回半份历史。
func itemStringsFromSession(ctx context.Context, q sessionQuerier, row *sessionRow) ([]string, error) {
	return itemStringsFromRow(ctx, q, row, map[string]bool{})
}

func itemStringsFromRow(ctx context.Context, q sessionQuerier, row *sessionRow, visited map[string]bool) ([]string, error) {
	if visited[row.ID] {
		return nil, corruptHistory("会话 %s 的父链存在循环", row.ID)
	}
	visited[row.ID] = true
	start := 0
	var prefix []string
	if row.ParentID != "" {
		parent, err := loadSessionRow(ctx, q, `WHERE rs.id=?`, row.ParentID)
		if err != nil {
			return nil, err
		}
		if parent == nil {
			return nil, corruptHistory("会话 %s 的父会话 %s 不存在", row.ID, row.ParentID)
		}
		prefix, err = itemStringsFromRow(ctx, q, parent, visited)
		if err != nil {
			return nil, err
		}
		if row.PrefixCount < 0 || row.PrefixCount > len(prefix) {
			return nil, corruptHistory("会话 %s 的共享前缀 %d 超过父会话历史长度 %d", row.ID, row.PrefixCount, len(prefix))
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
			return nil, corruptHistory("旧格式会话 %s 不能作为共享前缀的子会话", row.ID)
		}
		own, err = legacyItems(row.MessagesJSON)
	}
	if err != nil {
		return nil, err
	}
	if row.Format == historyFormatItems && start+len(own) != row.MessageCount {
		return nil, corruptHistory("会话 %s 的历史条数不符: 期望 %d，实际 %d", row.ID, row.MessageCount, start+len(own))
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
			return nil, corruptHistory("会话 %s 的历史条目序号不连续: 期望 %d，实际 %d", sessionID, start+len(items), seq)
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
// 分支等覆盖关系不成立时再退回逐条比较。前缀为 0 表示按根保存。
// 调用方保证 full 非空；preferredID 非空时先尝试该会话，再查其余候选（排除 excludeID）。
func chooseSessionParent(ctx context.Context, q sessionQuerier, conversationID, headHash string, full []string, excludeID, preferredID string) (string, int, error) {
	if conversationID == "" {
		return "", 0, nil
	}
	compare := func(candidate *sessionRow) (string, int, error) {
		if candidate == nil || candidate.HeadHash != headHash {
			return "", 0, nil
		}
		if candidate.MessageCount <= len(full) && candidate.HistoryHash != "" &&
			extendHistoryHash("", full[:candidate.MessageCount]) == candidate.HistoryHash {
			return candidate.ID, candidate.MessageCount, nil
		}
		candidateItems, err := itemStringsFromSession(ctx, q, candidate)
		if errors.Is(err, errCorruptHistory) {
			// 坏候选只影响存储复用：本轮不与它共享，按根保存，交给清理删除坏会话。
			log.Printf("[Session-Prefix] 跳过历史损坏的父候选 %s: %v", candidate.ID, err)
			return "", 0, nil
		}
		if err != nil {
			return "", 0, err
		}
		prefix := commonPrefix(candidateItems, full)
		if prefix == 0 {
			return "", 0, nil
		}
		return candidate.ID, prefix, nil
	}
	if preferredID != "" {
		candidate, err := loadSessionRow(ctx, q, `WHERE rs.id=?`, preferredID)
		if err != nil {
			return "", 0, err
		}
		if id, prefix, err := compare(candidate); err != nil || prefix > 0 {
			return id, prefix, err
		}
	}
	candidate, err := loadSessionRow(ctx, q, `WHERE rs.conversation_id=? AND rs.head_hash=? AND rs.history_format=? AND rs.id<>?
		ORDER BY rs.created_at DESC, rs.id DESC LIMIT 1`, conversationID, headHash, historyFormatItems, excludeID)
	if err != nil {
		return "", 0, err
	}
	return compare(candidate)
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

// detachChildren 把仍引用即将被重写或删除的父会话的直接子会话转为根：
// 复制子会话的共享前缀条目并清零 parent_id，避免父前缀变更或消失后子会话无法还原。
// exclude 内的子会话（与父同在删除集合）无需物化。历史已损坏、无法物化的子会话不报错，
// 而是返回给调用方决定处理方式；SQL 错误照常返回。
func detachChildren(ctx context.Context, tx *sql.Tx, parentIDs, exclude []string) ([]string, error) {
	parents, err := json.Marshal(parentIDs)
	if err != nil {
		return nil, err
	}
	excluded, err := json.Marshal(exclude)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id FROM response_sessions
		WHERE parent_id IN (SELECT value FROM json_each(?)) AND id NOT IN (SELECT value FROM json_each(?))`, string(parents), string(excluded))
	if err != nil {
		return nil, err
	}
	var children []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		children = append(children, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var broken []string
	for _, id := range children {
		err := detachChild(ctx, tx, id)
		if errors.Is(err, errCorruptHistory) {
			log.Printf("[Session-Prefix] 子会话 %s 无法物化: %v", id, err)
			broken = append(broken, id)
			continue
		}
		if err != nil {
			return nil, err
		}
	}
	return broken, nil
}

// detachChild 复用读路径展开父链，缺失父、越界与条数不符都按损坏显式报错。
func detachChild(ctx context.Context, tx *sql.Tx, childID string) error {
	child, err := loadSessionRow(ctx, tx, `WHERE rs.id=?`, childID)
	if err != nil {
		return err
	}
	items, err := itemStringsFromSession(ctx, tx, child)
	if err != nil {
		return err
	}
	if err := insertHistoryItems(ctx, tx, childID, 0, items[:child.PrefixCount]); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE response_sessions SET parent_id='', prefix_count=0 WHERE id=?`, childID)
	return err
}
