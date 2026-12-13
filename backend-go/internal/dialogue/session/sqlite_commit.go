package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// history_format 取值：旧行把整份历史存在 messages_json，新行逐条存在 response_session_items。
const (
	historyFormatJSON  = 0
	historyFormatItems = 1
)

// historyWrite 是本轮要写入的条目：下标 base 之前的条目已在库中，items 从 base 开始。
// replace 时 base 为 0，items 即完整历史。
type historyWrite struct {
	base  int
	items []string
}

func encodeHistoryItems(items []types.ResponsesItem, offset int) ([]string, error) {
	encoded := make([]string, len(items))
	for index := range items {
		data, err := json.Marshal(items[index])
		if err != nil {
			return nil, fmt.Errorf("编码会话历史第 %d 项失败: %w", offset+index, err)
		}
		encoded[index] = string(data)
	}
	return encoded, nil
}

// writeHistoryItems 删除 base 及之后的条目再写入，base 为 0 即整份重写。
func writeHistoryItems(ctx context.Context, tx *sql.Tx, sessionID string, base int, items []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM response_session_items WHERE session_id=? AND seq>=?`, sessionID, base); err != nil {
		return err
	}
	return insertHistoryItems(ctx, tx, sessionID, base, items)
}

// commit 将正文、版本、response 归属及 registry 别名放入同一事务。
// 同一会话的普通续轮只追加新条目；compaction 和旧格式首次提交整份重写并回到根，
// 独立新会话和并发分支与同对话的已有会话共享前缀，只写入前缀之后的条目。
func (s *sqliteStore) commit(ctx context.Context, next *Session, write historyWrite, expected int64, replace bool, responseID, owner, alias string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Session")
	var format int
	var version int64
	var existingParent, existingHead, existingHistoryHash string
	var existingPrefix, existingCount int
	err = tx.QueryRowContext(ctx, `SELECT version, history_format, parent_id, prefix_count, head_hash, history_hash, message_count FROM response_sessions WHERE id=?`, next.ID).Scan(&version, &format, &existingParent, &existingPrefix, &existingHead, &existingHistoryHash, &existingCount)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("会话已删除，不能保存晚到响应")
	}
	if err != nil {
		return err
	}
	sameVersion := version == expected
	committed := *next
	parentID, prefix, headHash, historyHash := existingParent, existingPrefix, existingHead, existingHistoryHash
	if sameVersion && !replace && format == historyFormatItems && write.base > 0 {
		// 普通续轮：同版本快照的边界就是库中末尾，只在末尾追加，父链不变。
		if write.base != existingCount {
			return fmt.Errorf("会话 %s 提交边界 %d 与已存条数 %d 不一致", next.ID, write.base, existingCount)
		}
		if historyHash != "" {
			historyHash = extendHistoryHash(historyHash, write.items)
		}
		err = insertHistoryItems(ctx, tx, committed.ID, write.base, write.items)
	} else {
		full := write.items
		if write.base != 0 {
			if full, err = encodeHistoryItems(next.Messages, 0); err != nil {
				return err
			}
		}
		headHash = headHashOf(full)
		var prefixHashes []string
		if !replace && format == historyFormatItems && len(full) > 0 && (!sameVersion || existingCount <= 0) {
			prefixHashes = computeHistoryPrefixHashes(full)
			historyHash = prefixHashes[len(prefixHashes)-1]
		} else {
			historyHash = extendHistoryHash("", full)
		}
		parentID, prefix = "", 0
		switch {
		case sameVersion && existingCount > 0:
			// 已有历史整份重写时回到根，先物化依赖旧前缀的子会话。
			// 提交路径不连带删除，坏子会话交给清理处理；本次重写显式失败。
			var broken []string
			broken, err = detachChildren(ctx, tx, []string{committed.ID}, []string{committed.ID})
			if err == nil && len(broken) > 0 {
				err = fmt.Errorf("会话 %s 的子会话 %v 历史已损坏，无法在重写前物化", committed.ID, broken)
			}
		case !replace && format == historyFormatItems && len(full) > 0:
			// 独立新会话或并发分支：找同对话中首条目相同、最近创建的会话共享前缀。
			// 分支时原会话（version 冲突者）优先作为候选，避免被无关分支污染。
			preferred := ""
			if !sameVersion {
				preferred = next.ID
			}
			parentID, prefix, err = chooseSessionParent(ctx, tx, next.ConversationID, headHash, full, prefixHashes, next.ID, preferred)
		}
		if err != nil {
			return err
		}
		if !sameVersion {
			// 同一父边界允许多个成功响应，各自保存分支，不能合入已推进的正文。
			id, err := generateID("sess")
			if err != nil {
				return err
			}
			committed.ID = id
			_, err = tx.ExecContext(ctx, `INSERT INTO response_sessions(id,conversation_id,messages_json,history_format,message_count,last_response_id,created_at,last_access_at,total_tokens,has_vision_content,version,parent_id,prefix_count,head_hash,history_hash) VALUES (?,?,'[]',?,?,?,?,?,?,?,?,?,?,?,?)`,
				id, next.ConversationID, historyFormatItems, len(next.Messages), next.LastResponseID, next.CreatedAt.Unix(), next.LastAccessAt.Unix(), next.TotalTokens, boolToInt(next.HasVisionContent), next.Version, parentID, prefix, headHash, historyHash)
			if err != nil {
				return err
			}
		}
		err = writeHistoryItems(ctx, tx, committed.ID, prefix, full[prefix:])
	}
	if err != nil {
		return err
	}
	if sameVersion {
		_, err := tx.ExecContext(ctx, `UPDATE response_sessions SET conversation_id=?,messages_json='[]',history_format=?,message_count=?,last_response_id=?,last_access_at=?,total_tokens=?,has_vision_content=?,version=?,parent_id=?,prefix_count=?,head_hash=?,history_hash=? WHERE id=?`,
			next.ConversationID, historyFormatItems, len(next.Messages), next.LastResponseID, next.LastAccessAt.Unix(), next.TotalTokens,
			boolToInt(next.HasVisionContent), next.Version, parentID, prefix, headHash, historyHash, committed.ID)
		if err != nil {
			return err
		}
	}
	boundary, err := json.Marshal(boundaryOf(&committed))
	if err != nil {
		return err
	}
	if responseID != "" {
		result, err := tx.ExecContext(ctx, `INSERT INTO response_session_mappings (response_id,session_id,upstream_identity,alias_key,boundary_json) VALUES (?,?,?,?,?) ON CONFLICT(response_id) DO NOTHING`, responseID, committed.ID, owner, alias, string(boundary))
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed != 1 {
			return fmt.Errorf("response ID 已存在，拒绝覆盖历史归属")
		}
	}
	if replace {
		if alias != "" {
			if _, err = tx.ExecContext(ctx, `DELETE FROM conversation_aliases WHERE alias_key IN (SELECT alias_key FROM response_session_mappings WHERE session_id=? AND response_id!=?)`, committed.ID, responseID); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM response_session_mappings WHERE session_id=? AND response_id!=?`, committed.ID, responseID); err != nil {
			return err
		}
	}
	if alias != "" {
		result, err := tx.ExecContext(ctx, `INSERT INTO conversation_aliases(alias_key,conversation_id) VALUES (?,?) ON CONFLICT(alias_key) DO UPDATE SET conversation_id=excluded.conversation_id WHERE conversation_aliases.conversation_id=excluded.conversation_id`, alias, next.ConversationID)
		if err != nil {
			return err
		}
		changed, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if changed != 1 {
			return fmt.Errorf("response ID 别名属于其他对话")
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO response_session_access(session_id,last_access_at) VALUES (?,?) ON CONFLICT(session_id) DO UPDATE SET last_access_at=excluded.last_access_at`, committed.ID, next.LastAccessAt.Unix()); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	next.ID = committed.ID
	return nil
}
