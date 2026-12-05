package session

import "time"

// CacheStatus 只统计管理器持有的缓存和租约，不遍历或编码历史正文。
// HistoryBytes 不包含请求快照或 JSON 临时缓冲；ActiveSnapshotBytes 为各轮开始时的快照估算。
// 快照间的不可变字符串可能共享，两个字节统计不能相加作为实际堆占用。
type CacheStatus struct {
	Sessions            int `json:"sessions"`
	HistoryBytes        int `json:"history_bytes"`
	HistoryLimit        int `json:"history_limit_bytes"`
	ResponseIDs         int `json:"response_ids"`
	ActiveSessions      int `json:"active_sessions"`
	ActiveTurns         int `json:"active_turns"`
	PinnedBytes         int `json:"pinned_history_bytes"`
	ActiveSnapshotBytes int `json:"active_snapshot_bytes"`
}

func (sm *SessionManager) CacheStatus() CacheStatus {
	if sm == nil {
		return CacheStatus{}
	}
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	status := CacheStatus{
		Sessions: len(sm.sessions), HistoryBytes: sm.loadedBytes,
		HistoryLimit: sm.historyBudget(), ResponseIDs: len(sm.responseMapping),
		ActiveSessions:      len(sm.active),
		ActiveSnapshotBytes: sm.activeSnapshotBytes,
	}
	for id, count := range sm.active {
		status.ActiveTurns += count
		status.PinnedBytes += sm.sessionBytes[id]
	}
	return status
}

// 租约保护 SQLite 历史，隔离快照归请求持有；两者都不依赖缓存继续驻留。
// 预算只淘汰缓存引用，不删除历史，也不释放在途租约。
func (sm *SessionManager) pruneCacheLocked(keep string) {
	if sm.store == nil {
		return
	}
	budget := sm.historyBudget()
	for (sm.maxLoadedSessions > 0 && len(sm.sessions) > sm.maxLoadedSessions) || (budget > 0 && sm.loadedBytes > budget) {
		var oldest *Session
		for id, candidate := range sm.sessions {
			if id != keep && (oldest == nil || candidate.LastAccessAt.Before(oldest.LastAccessAt)) {
				oldest = candidate
			}
		}
		if oldest == nil {
			return
		}
		sm.removeCachedSessionLocked(oldest.ID)
	}
}

// evictIdleCacheLocked 只在后台清理中运行：空闲且无租约的缓存退出内存，历史仍可从 SQLite 恢复。
// 内存模式下缓存即唯一历史，不按空闲淘汰。
func (sm *SessionManager) evictIdleCacheLocked(now time.Time) {
	if sm.store == nil || sm.cacheIdleTTL <= 0 {
		return
	}
	cutoff := now.Add(-sm.cacheIdleTTL)
	var idle []string
	for id, current := range sm.sessions {
		if sm.active[id] == 0 && current.LastAccessAt.Before(cutoff) {
			idle = append(idle, id)
		}
	}
	for _, id := range idle {
		sm.removeCachedSessionLocked(id)
	}
}

// 按正文、扩展字段和容器开销记账，不声称它等于进程实际堆占用。
func sessionCacheBytes(current *Session) int {
	size := 192 + len(current.ID) + len(current.ConversationID) + len(current.LastResponseID)
	for _, item := range current.Messages {
		size += 384 + len(item.ID) + len(item.Type) + len(item.Status) + len(item.Role) + len(item.CallID) + len(item.Name) + len(item.Arguments) + len(item.Namespace) + len(item.Execution) + len(item.Signature)
		for _, value := range []any{item.Content, item.Summary, item.Tools, item.EncryptedContent, item.Action} {
			size += historyValueBytes(value)
		}
		for key, value := range item.Extra {
			size += len(key) + len(value) + 64
		}
		if item.ToolUse != nil {
			size += 64 + len(item.ToolUse.ID) + len(item.ToolUse.Name) + historyValueBytes(item.ToolUse.Input)
		}
	}
	return size
}

func historyValueBytes(value any) int {
	switch value := value.(type) {
	case string:
		return len(value)
	case []any:
		size := 24 + 16*len(value)
		for _, item := range value {
			size += historyValueBytes(item)
		}
		return size
	case map[string]any:
		size := 64
		for key, item := range value {
			size += 64 + len(key) + historyValueBytes(item)
		}
		return size
	default:
		return 16
	}
}
