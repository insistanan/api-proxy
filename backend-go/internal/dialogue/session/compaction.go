package session

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"insistanan/api-proxy/internal/protocol/types"
)

// CompactionReference 与主历史在同一事务发布，引用内容只保存在网关。
type CompactionReference struct {
	ID    string
	Scope string
	Items []types.ResponsesItem
}

func (sm *SessionManager) RequireCompactionStore(ctx context.Context) error {
	if err := sm.mu.RLockContext(ctx); err != nil {
		return err
	}
	defer sm.mu.RUnlock()
	if sm.store == nil {
		return fmt.Errorf("摘要引用需要持久化会话存储")
	}
	return nil
}

func (t *Turn) CommitCompaction(ctx context.Context, output []types.ResponsesItem, ref CompactionReference) error {
	return t.manager.commitSnapshot(ctx, t.Snapshot, output, 0, false, ref.ID, "api-proxy-compaction", true, &ref)
}

// ResolveCompaction 不创建或恢复不存在的历史；引用随所属 session 的删除和 TTL 失效。
func (sm *SessionManager) ResolveCompaction(ctx context.Context, id, scope string) ([]types.ResponsesItem, error) {
	if err := sm.mu.RLockContext(ctx); err != nil {
		return nil, err
	}
	defer sm.mu.RUnlock()
	if sm.store == nil {
		return nil, fmt.Errorf("摘要引用需要持久化会话存储")
	}
	var encoded, owner, sessionID string
	var accessed int64
	err := sm.store.db.QueryRowContext(ctx, `SELECT lc.items_json,lc.scope,rs.id,COALESCE(rsa.last_access_at,rs.last_access_at)
		FROM response_compactions lc JOIN response_sessions rs ON rs.id=lc.session_id
		LEFT JOIN response_session_access rsa ON rsa.session_id=rs.id WHERE lc.id=?`, id).
		Scan(&encoded, &owner, &sessionID, &accessed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &HistoryError{Message: "网关摘要引用不存在或已清理，请提供完整历史重新压缩"}
	}
	if err != nil {
		return nil, fmt.Errorf("读取摘要引用失败: %w", err)
	}
	if owner != scope {
		return nil, &HistoryError{Message: "网关摘要引用不属于当前调用方或会话"}
	}
	if sm.maxAge > 0 && time.Since(time.Unix(accessed, 0)) > sm.maxAge && sm.active[sessionID] == 0 {
		return nil, &HistoryError{Message: "网关摘要引用已过期，请提供完整历史重新压缩"}
	}
	var items []types.ResponsesItem
	if err := json.Unmarshal([]byte(encoded), &items); err != nil {
		return nil, fmt.Errorf("解析持久化摘要失败: %w", err)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("持久化摘要为空")
	}
	return items, nil
}
