package sensitive

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

// 会话 ID 在唯一索引中单独匹配，允许先记录、后关联会话。
// 去重身份由稳定字段与内容摘要生成，不依赖展示文案：修改摘要窗口、隐藏标签或
// 元数据首行的措辞，不会改变同一事件（同请求、同规则、同内容）的聚合身份。
// 旧记录没有内容摘要，只能退回按首行与摘要文本生成，保持既有聚合结果不变。
func blockedLogRepeatKey(entry BlockedLog) string {
	if entry.Command != "" || entry.CommandHash != "" || entry.AIReview != nil {
		return ""
	}
	if entry.ActualAction != "" || entry.Stage != "" || entry.ConfigMode != "" {
		if entry.ActualAction != BlockedLogActionMasked && entry.ActualAction != BlockedLogActionAudited || entry.ContentDigest == [32]byte{} {
			return ""
		}
		switch entry.BlockType {
		case BlockTypeSensitiveInfo, BlockTypeCredential, BlockTypeCustomRule:
			return "v2:" + repeatDigest(entry, entry.ConfigMode, entry.Stage, entry.ActualAction, entry.Source, entry.Path)
		default:
			return ""
		}
	}
	// 只在迁移旧格式时读取摘要。没有原文身份的隐藏标签不能参与归并。
	header, body, ok := strings.Cut(entry.PromptSnippet, "\n")
	mode, _, _ := strings.Cut(header, " ")
	if !ok || strings.TrimSpace(body) == "" || (mode != "mode=mask" && mode != "mode=audit") {
		return ""
	}
	switch entry.BlockType {
	case BlockTypeSensitiveInfo:
	case BlockTypeCredential, BlockTypeCustomRule:
		// 旧记录只剩规则标签时，无法判定原值是否相同。
		if entry.ContentDigest == [32]byte{} && !reservedPlaceholderPattern.MatchString(body) {
			return ""
		}
	default:
		return ""
	}
	if entry.ContentDigest == [32]byte{} && strings.HasPrefix(strings.TrimSpace(body), "[") && strings.HasSuffix(strings.TrimSpace(body), "]") {
		return ""
	}
	return repeatDigest(entry, entry.PromptSnippet)
}

func repeatDigest(entry BlockedLog, identity ...string) string {
	h := sha256.New()
	for _, field := range []string{entry.APIType, entry.BlockType, entry.RuleName, entry.Model, entry.ChannelName} {
		fmt.Fprintf(h, "%d:%s", len(field), field)
	}
	for _, field := range identity {
		fmt.Fprintf(h, "%d:%s", len(field), field)
	}
	h.Write(entry.ContentDigest[:])
	return hex.EncodeToString(h.Sum(nil))
}

func (s *BlockedStore) initBlockedRepeats() error {
	ctx := context.Background()
	err := sqlitedb.WithWriteTx(ctx, s.db, "BlockedLogs", func(tx *sql.Tx) error {
		var initialized bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master
			WHERE type='index' AND name='idx_blocked_logs_repeat_key')`).Scan(&initialized); err != nil {
			return err
		}
		if initialized {
			return nil
		}
		if _, err := tx.ExecContext(ctx, `CREATE UNIQUE INDEX idx_blocked_logs_repeat_key
			ON blocked_logs(conversation_id, repeat_key) WHERE conversation_id <> '' AND repeat_key <> ''`); err != nil {
			return err
		}
		// 倒序处理，保留最新一条的 ID。每批读完关闭游标后再修改同表。
		var before int64 = 1<<63 - 1
		for {
			rows, err := tx.QueryContext(ctx, blockedLogSelect+` WHERE id < ? AND repeat_key = '' AND conversation_id <> ''
				AND block_type IN ('sensitive_info','credential','custom_rule')
				AND (prompt_snippet GLOB 'mode=mask *' OR prompt_snippet GLOB 'mode=audit *')
				ORDER BY id DESC LIMIT 256`, before)
			if err != nil {
				return err
			}
			var entries []BlockedLog
			for rows.Next() {
				entry, err := scanBlockedLog(rows)
				if err != nil {
					_ = rows.Close()
					return err
				}
				before = entry.ID
				entries = append(entries, entry)
			}
			if err := rows.Err(); err != nil {
				_ = rows.Close()
				return err
			}
			if err := rows.Close(); err != nil {
				return err
			}
			for _, entry := range entries {
				if key := blockedLogRepeatKey(entry); key != "" {
					if err := mergeBlockedLog(ctx, tx, entry.ID, entry.ConversationID, key); err != nil {
						return err
					}
				}
			}
			if len(entries) < 256 {
				return nil
			}
		}
	})
	if err != nil {
		return fmt.Errorf("迁移重复脱敏记录失败: %w", err)
	}
	return nil
}

func assignBlockedLogs(ctx context.Context, tx *sql.Tx, requestID, conversationID string) error {
	if _, err := tx.ExecContext(ctx, `UPDATE blocked_logs SET conversation_id = ?
		WHERE request_id = ? AND conversation_id = '' AND repeat_key = ''`, conversationID, requestID); err != nil {
		return fmt.Errorf("关联拦截记录会话失败: %w", err)
	}
	for {
		var id int64
		var key string
		err := tx.QueryRowContext(ctx, `SELECT id, repeat_key FROM blocked_logs
			WHERE request_id = ? AND conversation_id = '' LIMIT 1`, requestID).Scan(&id, &key)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("读取待关联脱敏记录失败: %w", err)
		}
		if err := mergeBlockedLog(ctx, tx, id, conversationID, key); err != nil {
			return fmt.Errorf("合并会话脱敏记录失败: %w", err)
		}
	}
}

// 迁移与迟到的会话关联共用同一事务合并逻辑，旧请求不能覆盖最近一次命中。
func mergeBlockedLog(ctx context.Context, tx *sql.Tx, id int64, conversationID, key string) error {
	result, err := tx.ExecContext(ctx, `UPDATE blocked_logs AS target SET
		hit_count = target.hit_count + src.hit_count,
		request_id = CASE WHEN (src.timestamp, src.id) > (target.timestamp, target.id)
			THEN src.request_id ELSE target.request_id END,
		mask_ref = CASE WHEN (src.timestamp, src.id) > (target.timestamp, target.id)
			THEN src.mask_ref ELSE target.mask_ref END,
		mask_ref_kind = CASE WHEN (src.timestamp, src.id) > (target.timestamp, target.id)
			THEN src.mask_ref_kind ELSE target.mask_ref_kind END,
		mask_ref_truncated = CASE WHEN (src.timestamp, src.id) > (target.timestamp, target.id)
			THEN src.mask_ref_truncated ELSE target.mask_ref_truncated END,
		prompt_snippet = CASE WHEN (src.timestamp, src.id) > (target.timestamp, target.id)
			THEN src.prompt_snippet ELSE target.prompt_snippet END,
		timestamp = MAX(target.timestamp, src.timestamp),
		created_at = MIN(target.created_at, src.created_at)
		FROM blocked_logs AS src WHERE src.id = ? AND target.conversation_id = ? AND target.repeat_key = ?
		AND target.conversation_id <> '' AND target.repeat_key <> ''`, id, conversationID, key)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		_, err = tx.ExecContext(ctx, `UPDATE blocked_logs SET conversation_id = ?, repeat_key = ? WHERE id = ?`, conversationID, key, id)
	} else {
		_, err = tx.ExecContext(ctx, `DELETE FROM blocked_logs WHERE id = ?`, id)
	}
	return err
}
