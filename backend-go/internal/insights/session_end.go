package insights

import (
	"context"
	"errors"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/storage/sqlitedb"
)

type idleSession struct {
	key, lastRequestID, reply string
	localKey                  string
	lastAt                    int64
	turnNumber                int
}

func (e *Extractor) finishIdleSessions(ctx context.Context, now time.Time) error {
	rows, err := e.store.db.QueryContext(ctx, `SELECT s.session_key, s.last_at, s.last_request_id,
		COALESCE(t.turn_no, 0), COALESCE(t.assistant_text, ''), s.local_key
		FROM sessions s LEFT JOIN turns t ON t.session_key=s.session_key AND t.turn_no=(SELECT max(turn_no) FROM turns WHERE session_key=s.session_key)
		WHERE s.ended_at=0 AND s.last_at<=? ORDER BY s.last_at LIMIT 200`, now.Add(-3*time.Hour).UnixMilli())
	if err != nil {
		return fmt.Errorf("读取待结束会话失败: %w", err)
	}
	defer rows.Close()
	pending := []idleSession{}
	for rows.Next() {
		var session idleSession
		if err := rows.Scan(&session.key, &session.lastAt, &session.lastRequestID, &session.turnNumber, &session.reply, &session.localKey); err != nil {
			return err
		}
		pending = append(pending, session)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// 释放唯一连接后才能读取回复或开启写事务。
	if err := rows.Close(); err != nil {
		return err
	}
	var errs []error
	for _, session := range pending {
		if session.turnNumber > 0 && session.reply == "" && session.localKey == "" {
			// 同一主人轮次可能包含多个工具续轮请求，最终回复属于会话最后一次请求。
			session.reply, err = e.source.ReadReply(ctx, session.lastRequestID)
			if err != nil {
				// 单个会话读不到回复不应阻塞其余会话结束，下一轮会重试。
				errs = append(errs, fmt.Errorf("补全会话 %s 最后回复失败: %w", session.key, err))
				continue
			}
		}
		if err := e.store.finishSession(ctx, session, now.UnixMilli()); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func (s *Store) finishSession(ctx context.Context, session idleSession, endedAt int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlitedb.Rollback(tx, "Insights")
	result, err := tx.ExecContext(ctx, `UPDATE sessions SET ended_at=? WHERE session_key=? AND last_at=? AND last_request_id=? AND ended_at=0`,
		endedAt, session.key, session.lastAt, session.lastRequestID)
	if err != nil {
		return fmt.Errorf("标记会话结束失败: %w", err)
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count > 0 && session.reply != "" && session.turnNumber > 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE turns SET assistant_text=? WHERE session_key=? AND turn_no=? AND assistant_text=''`,
			limitReply(session.reply), session.key, session.turnNumber); err != nil {
			return fmt.Errorf("保存会话末轮回复失败: %w", err)
		}
	}
	return tx.Commit()
}
