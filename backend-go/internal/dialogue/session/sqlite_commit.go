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

// commit 将正文、版本、response 归属及 registry 别名放入同一事务。
// 同一会话的普通续轮只追加新条目；compaction、并发分支和旧格式首次提交才整份重写。
func (s *sqliteStore) commit(ctx context.Context, next *Session, write historyWrite, expected int64, replace bool, responseID, owner, alias string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Session")
	var format int
	var existingParent, existingHead, existingHistoryHash string
	var existingPrefix, existingCount int
	err = tx.QueryRowContext(ctx, `SELECT history_format, parent_id, prefix_count, head_hash, history_hash, message_count FROM response_sessions WHERE id=?`, next.ID).Scan(&format, &existingParent, &existingPrefix, &existingHead, &existingHistoryHash, &existingCount)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("会话已删除，不能保存晚到响应")
	}
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `UPDATE response_sessions SET conversation_id=?,messages_json='[]',history_format=?,message_count=?,last_response_id=?,last_access_at=?,total_tokens=?,has_vision_content=?,version=? WHERE id=? AND version=?`, next.ConversationID, historyFormatItems, len(next.Messages), next.LastResponseID, next.LastAccessAt.Unix(), next.TotalTokens, boolToInt(next.HasVisionContent), next.Version, next.ID, expected)
	if err != nil {
		return err
	}
	changed, err := result.RowsAffected()
	if err != nil {
		return err
	}
	committed := *next
	// 增量追加只会在共享前缀之后写入新条目，父链保持不变。
	incremental := changed == 1 && !replace && format == historyFormatItems && write.base > 0
	parentID, prefix, headHash := existingParent, existingPrefix, existingHead
	historyHash := existingHistoryHash
	var full []string
	if !incremental {
		full = write.items
		if write.base != 0 {
			var err error
			if full, err = encodeHistoryItems(next.Messages, 0); err != nil {
				return err
			}
		}
		headHash = headHashOf(full)
		historyHash = historyHashOf(full, len(full))
		switch {
		case replace:
			// compaction 整份重写，回到根；先物化仍引用本会话的子会话。
			if changed == 1 {
				if err := detachChildren(ctx, tx, []string{committed.ID}); err != nil {
					return err
				}
			}
			parentID, prefix = "", 0
		case format == historyFormatItems && len(full) > 0:
			// 独立新会话或并发分支：找同对话中首条目相同、最近创建的会话共享前缀。
			// 分支时原会话（version 冲突者）优先作为候选，避免被无关分支污染。
			exclude, preferred := next.ID, ""
			if changed != 1 {
				exclude, preferred = "", next.ID
			}
			if parentID, prefix, err = chooseSessionParent(ctx, tx, next.ConversationID, headHash, full, exclude, preferred); err != nil {
				return err
			}
		default:
			parentID, prefix = "", 0
		}
		if changed != 1 {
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
	}
	if incremental {
		// base 之后的父行即将被删除；前缀越过 base 的子会话必须先物化。
		if err := detachChildrenBeyond(ctx, tx, committed.ID, write.base); err != nil {
			return err
		}
		// 只有整段追加才能沿用旧哈希；回退到更早边界时无法从旧哈希推出前缀，置空以退回逐条比较。
		if write.base != existingCount {
			historyHash = ""
		} else if historyHash != "" {
			historyHash = extendHistoryHash(historyHash, write.items)
		}
		err = writeHistoryItems(ctx, tx, committed.ID, write.base, write.items)
		if err == nil {
			_, err = tx.ExecContext(ctx, `UPDATE response_sessions SET history_hash=? WHERE id=?`, historyHash, committed.ID)
		}
	} else {
		err = writeHistoryItems(ctx, tx, committed.ID, prefix, full[prefix:])
		if err == nil && changed == 1 {
			_, err = tx.ExecContext(ctx, `UPDATE response_sessions SET parent_id=?,prefix_count=?,head_hash=?,history_hash=? WHERE id=?`, parentID, prefix, headHash, historyHash, committed.ID)
		}
	}
	if err != nil {
		return err
	}
	boundary, err := json.Marshal(boundaryOf(&committed))
	if err != nil {
		return err
	}
	if responseID != "" {
		result, err = tx.ExecContext(ctx, `INSERT INTO response_session_mappings (response_id,session_id,upstream_identity,alias_key,boundary_json) VALUES (?,?,?,?,?) ON CONFLICT(response_id) DO NOTHING`, responseID, committed.ID, owner, alias, string(boundary))
		if err != nil {
			return err
		}
		changed, err = result.RowsAffected()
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
		result, err = tx.ExecContext(ctx, `INSERT INTO conversation_aliases(alias_key,conversation_id) VALUES (?,?) ON CONFLICT(alias_key) DO UPDATE SET conversation_id=excluded.conversation_id WHERE conversation_aliases.conversation_id=excluded.conversation_id`, alias, next.ConversationID)
		if err != nil {
			return err
		}
		changed, err = result.RowsAffected()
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
