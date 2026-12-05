package session

import (
	"context"
	"database/sql"
	"fmt"
)

// HistoryError 表示客户端引用的历史不可恢复，不属于上游渠道故障。
type HistoryError struct{ Message string }

func (e *HistoryError) Error() string            { return e.Message }
func (e *HistoryError) ClientRequestError() bool { return true }

// ResponseOwner 按 response ID 查询生成它的凭据组合；旧记录无归属时不得复用链。
func (sm *SessionManager) ResponseOwner(ctx context.Context, responseID string) (string, bool, error) {
	if err := sm.mu.RLockContext(ctx); err != nil {
		return "", false, err
	}
	defer sm.mu.RUnlock()
	if sm.store == nil {
		if _, exists := sm.responseMapping[responseID]; !exists {
			return "", false, nil
		}
		owner := sm.responseMapping[responseID].Owner
		return owner, owner != "", nil
	}
	var owner string
	err := sm.store.db.QueryRowContext(ctx, `SELECT upstream_identity FROM response_session_mappings WHERE response_id = ?`, responseID).Scan(&owner)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("读取 Responses 凭据归属失败: %w", err)
	}
	return owner, owner != "", nil
}

// 正反两向映射只经这两个函数修改，保证删除会话时按索引精确清理。
func (sm *SessionManager) setResponseMappingLocked(responseID string, ref responseReference) {
	if old, exists := sm.responseMapping[responseID]; exists && old.SessionID != ref.SessionID {
		sm.unindexResponseLocked(old.SessionID, responseID)
	}
	sm.responseMapping[responseID] = ref
	ids := sm.responseIndex[ref.SessionID]
	if ids == nil {
		ids = make(map[string]struct{})
		sm.responseIndex[ref.SessionID] = ids
	}
	ids[responseID] = struct{}{}
}

func (sm *SessionManager) forgetResponseMappingLocked(responseID string) {
	if ref, exists := sm.responseMapping[responseID]; exists {
		sm.unindexResponseLocked(ref.SessionID, responseID)
	}
	delete(sm.responseMapping, responseID)
}

func (sm *SessionManager) forgetSessionResponsesLocked(sessionID string) {
	for responseID := range sm.responseIndex[sessionID] {
		delete(sm.responseMapping, responseID)
	}
	delete(sm.responseIndex, sessionID)
}

func (sm *SessionManager) unindexResponseLocked(sessionID, responseID string) {
	ids := sm.responseIndex[sessionID]
	delete(ids, responseID)
	if len(ids) == 0 {
		delete(sm.responseIndex, sessionID)
	}
}
