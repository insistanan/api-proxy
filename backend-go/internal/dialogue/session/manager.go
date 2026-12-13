package session

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/dialogue/internal/syncstate"
	respitems "insistanan/api-proxy/internal/protocol/items"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/protocol/visionmedia"
)

// Session 使用协议层的纯数据类型。
type Session = types.Session

// SessionManager 会话管理器
type SessionManager struct {
	sessions            map[string]*Session            // sessionID → Session
	responseMapping     map[string]responseReference   // responseID → 历史边界与上游归属
	responseIndex       map[string]map[string]struct{} // sessionID → responseID 集合，与 responseMapping 同步
	mu                  syncstate.Mutex
	active              map[string]int
	activeSnapshotBytes int
	registry            *conversation.Registry

	// 清理配置
	maxAge      time.Duration // 最大保留时间
	maxMessages int           // 单会话消息上限，<= 0 表示不限制
	maxTokens   int           // 单会话 Token 上限，<= 0 表示不限制

	// 资源限制
	maxSessions       int // 全局最大 session 数，0 表示不限制
	maxLoadedSessions int // 内存缓存上限；持久化历史通过 response ID 按需恢复
	maxLoadedBytes    int
	cacheIdleTTL      time.Duration // 缓存空闲超过该时长且无租约时退出内存，SQLite 历史保留；<= 0 表示不按空闲淘汰
	budgetProvider    func() int    // 实时读取持久化设置；nil 时沿用 maxLoadedBytes
	cleanupInterval   func() time.Duration
	loadedBytes       int
	sessionBytes      map[string]int
	store             *sqliteStore
	stopCh            chan struct{}
	doneCh            chan struct{}
	stopOnce          sync.Once
}

func NewPersistentSessionManager(path string, maxAge time.Duration, maxMessages int, maxTokens int, cleanupInterval ...func() time.Duration) (*SessionManager, error) {
	store, err := newSQLiteStore(path)
	if err != nil {
		return nil, err
	}
	sm := newSessionManager(maxAge, maxMessages, maxTokens, store, cleanupInterval...)
	go sm.cleanupLoop()
	return sm, nil
}

// NewPersistentSessionManagerWithDB 借用共享连接；Stop 只停止会话后台任务。
func NewPersistentSessionManagerWithDB(db *sql.DB, maxAge time.Duration, maxMessages int, maxTokens int, cleanupInterval ...func() time.Duration) (*SessionManager, error) {
	store, err := newSQLiteStoreWithDB(db)
	if err != nil {
		return nil, err
	}
	sm := newSessionManager(maxAge, maxMessages, maxTokens, store, cleanupInterval...)
	go sm.cleanupLoop()
	return sm, nil
}

func newSessionManager(maxAge time.Duration, maxMessages int, maxTokens int, store *sqliteStore, cleanupInterval ...func() time.Duration) *SessionManager {
	interval := func() time.Duration { return 5 * time.Minute }
	if len(cleanupInterval) > 0 && cleanupInterval[0] != nil {
		interval = cleanupInterval[0]
	}
	return &SessionManager{
		sessions:          make(map[string]*Session),
		active:            make(map[string]int),
		responseMapping:   make(map[string]responseReference),
		responseIndex:     make(map[string]map[string]struct{}),
		maxAge:            maxAge,
		maxMessages:       maxMessages,
		maxTokens:         maxTokens,
		maxSessions:       0, // 默认不限制，由调用方按需设置
		maxLoadedSessions: 64,
		maxLoadedBytes:    16 << 20,
		cacheIdleTTL:      10 * time.Minute,
		sessionBytes:      make(map[string]int),
		store:             store,
		cleanupInterval:   interval,
		stopCh:            make(chan struct{}),
		doneCh:            make(chan struct{}),
	}
}

func (sm *SessionManager) Stop() {
	if sm == nil {
		return
	}
	sm.stopOnce.Do(func() {
		close(sm.stopCh)
		<-sm.doneCh
		if sm.store != nil {
			if err := sm.store.close(); err != nil {
				log.Printf("[Session] 关闭持久化存储失败: %v", err)
			}
		}
	})
}

// SetMaxSessions 设置全局最大 session 数量上限
// 设置为 0 表示不限制（默认）
// 达到上限时，新会话会触发淘汰最久未访问的 session
func (sm *SessionManager) SetMaxSessions(limit int) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.maxSessions = limit
}

// SetHistoryBudgetProvider 绑定实时预算来源（字节数，0 表示不缓存历史）。
// provider 内部只读取配置管理器，不得回调会话管理器，避免锁序问题。
func (sm *SessionManager) SetHistoryBudgetProvider(provider func() int) {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	sm.budgetProvider = provider
}

func (sm *SessionManager) historyBudget() int {
	if sm.budgetProvider != nil {
		return sm.budgetProvider()
	}
	return sm.maxLoadedBytes
}

// GetOrCreateSessionForConversation 返回隔离快照；生产请求通过 BeginTurn 同时固定版本和保留租约。
func (sm *SessionManager) GetOrCreateSessionForConversation(ctx context.Context, previous, conversationID string) (*Session, error) {
	result, _, err := sm.snapshot(ctx, previous, conversationID, false, false)
	return result, err
}

func (sm *SessionManager) snapshot(ctx context.Context, previous, conversationID string, pin, independent bool) (*Session, int, error) {
	var result *Session
	var owned bool
	var snapshotBytes int
	err := sm.withConversation(ctx, conversationID, func() error {
		if err := sm.mu.LockContext(ctx); err != nil {
			return err
		}
		defer sm.mu.Unlock()
		var err error
		result, owned, err = sm.getOrCreateLocked(ctx, strings.TrimSpace(previous), strings.TrimSpace(conversationID), independent)
		if err == nil && pin {
			sm.active[result.ID]++
			if cached := sm.sessions[result.ID]; cached != nil && len(result.Messages) == len(cached.Messages) {
				if size, ok := sm.sessionBytes[result.ID]; ok {
					snapshotBytes = size
				} else {
					snapshotBytes = sessionCacheBytes(result)
				}
			} else {
				snapshotBytes = sessionCacheBytes(result)
			}
			sm.activeSnapshotBytes += snapshotBytes
		}
		sm.pruneCacheLocked("")
		if err == nil && sm.sessions[result.ID] != nil {
			owned = false
		}
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	if owned {
		// 冷加载的独立历史在同一锁内已退出缓存，直接交给当前请求。
		// 恢复旧 response 前缀时脱离原数组，避免保留边界之后的正文。
		if len(result.Messages) < cap(result.Messages) {
			result.Messages = append([]types.ResponsesItem{}, result.Messages...)
		}
		return result, snapshotBytes, nil
	}
	cloned, err := cloneSession(result)
	if err != nil && pin {
		sm.release(result.ID, snapshotBytes)
	}
	return cloned, snapshotBytes, err
}

func (sm *SessionManager) getOrCreateLocked(ctx context.Context, previous, conversationID string, independent bool) (*Session, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	var current *Session
	owned := false
	var ref responseReference
	if previous != "" {
		var exists bool
		ref, exists = sm.responseMapping[previous]
		if !exists && sm.store != nil {
			var err error
			ref, _, err = sm.store.loadResponseReference(ctx, previous)
			if err != nil {
				return nil, false, err
			}
		}
		current = sm.sessions[ref.SessionID]
	} else if !independent && conversationID != "" {
		for _, candidate := range sm.sessions {
			if candidate.ConversationID == conversationID && (current == nil || candidate.LastAccessAt.After(current.LastAccessAt)) {
				current = candidate
			}
		}
	}
	if current == nil && sm.store != nil {
		var err error
		if previous != "" {
			current, err = sm.store.load(ctx, `WHERE rs.id=?`, ref.SessionID)
		} else if !independent && conversationID != "" {
			current, err = sm.store.load(ctx, `WHERE rs.conversation_id=? ORDER BY COALESCE(rsa.last_access_at,rs.last_access_at) DESC,rs.id DESC LIMIT 1`, conversationID)
		}
		if err != nil {
			return nil, false, err
		}
		owned = current != nil
	}
	if current != nil && sm.expired(current) && sm.active[current.ID] == 0 {
		sm.removeCachedSessionLocked(current.ID)
		current = nil
	}
	if current == nil {
		if previous != "" {
			return nil, false, &HistoryError{Message: "previous_response_id 未找到可恢复的本地会话，请开启新会话并提供完整历史"}
		}
		id, err := generateID("sess")
		if err != nil {
			return nil, false, err
		}
		now := time.Now()
		current = &Session{ID: id, ConversationID: conversationID, Messages: []types.ResponsesItem{}, CreatedAt: now, LastAccessAt: now}
		owned = true
		if sm.store != nil {
			removed, err := sm.store.create(ctx, current, sm.maxSessions, sm.activeIDsLocked())
			if err != nil {
				return nil, false, err
			}
			for _, id := range removed {
				sm.removeCachedSessionLocked(id)
			}
		}
	} else {
		candidate := *current
		if conversationID != "" && candidate.ConversationID != conversationID {
			return nil, false, &HistoryError{Message: "Responses 历史属于其他会话"}
		}
		now := time.Now()
		prevAccess := candidate.LastAccessAt
		candidate.LastAccessAt = now
		// 长 TTL 且无容量上限时，30 秒内已刷新的访问时间不重复落盘，降低单写入连接竞争。
		needTouch := sm.maxSessions > 0 || (sm.maxAge > 0 && sm.maxAge < 5*time.Minute) || now.Sub(prevAccess) >= 30*time.Second
		if sm.store != nil && needTouch {
			if err := sm.store.touch(ctx, &candidate); err != nil {
				return nil, false, err
			}
		}
		current = &candidate
	}
	if _, cached := sm.sessionBytes[current.ID]; cached {
		// 命中时只更新访问时间，历史正文未变，沿用已计算的缓存预算。
		sm.sessions[current.ID] = current
	} else {
		sm.cacheLoadedSessionLocked(current)
	}
	if previous != "" {
		sm.setResponseMappingLocked(previous, ref)
		result, err := responseSnapshot(current, previous, ref.Boundary)
		return result, owned, err
	}
	return current, owned, nil
}

func (sm *SessionManager) expired(current *Session) bool {
	return sm.maxAge > 0 && time.Since(current.LastAccessAt) > sm.maxAge
}

func (sm *SessionManager) activeIDsLocked() []string {
	ids := make([]string, 0, len(sm.active))
	for id, count := range sm.active {
		if count > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

func (sm *SessionManager) cacheLoadedSessionLocked(current *Session) {
	sm.cacheSizedSessionLocked(current, sessionCacheBytes(current))
}

func (sm *SessionManager) cacheSizedSessionLocked(current *Session, size int) {
	sm.loadedBytes -= sm.sessionBytes[current.ID]
	sm.sessionBytes[current.ID] = size
	sm.loadedBytes += size
	sm.sessions[current.ID] = current
	// 调用方尚在使用当前项；快照取得或提交完成后再次检查完整预算。
	sm.pruneCacheLocked(current.ID)
}
func (sm *SessionManager) removeCachedSessionLocked(id string) {
	sm.loadedBytes -= sm.sessionBytes[id]
	delete(sm.sessionBytes, id)
	delete(sm.sessions, id)
	sm.forgetSessionResponsesLocked(id)
}
func cloneSession(current *Session) (*Session, error) {
	if current == nil {
		return nil, nil
	}
	copy := *current
	var err error
	copy.Messages, err = cloneResponsesItems(current.Messages)
	return &copy, err
}
func cloneResponsesItems(items []types.ResponsesItem) ([]types.ResponsesItem, error) {
	if items == nil {
		return nil, nil
	}
	copied := make([]types.ResponsesItem, len(items))
	for i, item := range items {
		var err error
		copied[i], err = cloneHistoryItem(item)
		if err != nil {
			return nil, fmt.Errorf("复制会话历史第 %d 项失败: %w", i, err)
		}
	}
	return copied, nil
}

func (sm *SessionManager) commitSnapshot(ctx context.Context, current *Session, items []types.ResponsesItem, tokens int, vision bool, responseID, owner string, replace, independent bool) error {
	if current == nil {
		return fmt.Errorf("会话快照不能为空")
	}
	next := *current
	replace = replace || respitems.ResponsesItemsContainCompaction(items)
	if replace {
		next.Messages = items
		next.TotalTokens = 0
		next.HasVisionContent = false
	} else {
		next.Messages = respitems.MergeResponsesItemsDedup(current.Messages, items)
		next.TotalTokens += tokens
		next.HasVisionContent = next.HasVisionContent || vision
	}
	if !next.HasVisionContent {
		for _, item := range next.Messages {
			if visionmedia.ResponsesItemHasVisionContent(item) {
				next.HasVisionContent = true
				break
			}
		}
	}
	if responseID != "" || replace {
		next.LastResponseID = responseID
	}
	next.LastAccessAt = time.Now()
	next.Version++
	// 所有历史编码在全局锁外完成，失败不会留下任何半更新状态。
	// 非 replace 的合并只在旧历史末尾追加，普通续轮只编码新增条目。
	var write historyWrite
	if !replace {
		write.base = len(current.Messages)
	}
	var err error
	write.items, err = encodeHistoryItems(next.Messages[write.base:], write.base)
	if err != nil {
		return err
	}
	sm.mu.RLock()
	budget := sm.historyBudget()
	sm.mu.RUnlock()
	// 克隆不改变条目结构，记账在发布前只算一次；预算不足的历史直接持久化，不进缓存。
	size := sessionCacheBytes(&next)
	// 独立轮次（无 previous_response_id）每轮都携带完整历史，下一轮通常也不带 previous_response_id，
	// 提交后只落盘、不常驻缓存，避免同一对话随轮次线性堆积内存；被 response ID 引用时从 SQLite 重载。
	cacheHistory := sm.store == nil || (!independent && (budget <= 0 || size <= budget))
	originalIDBytes := len(next.ID)
	// 所有权随提交转移：调用方快照本就是请求独占的深拷贝（缓存命中 cloneSession，
	// 冷加载直接移交），新增 items 同样归请求所有，Commit 后不得再改动其中的容器。
	// 合并数组由 MergeResponsesItemsDedup 新建，缓存直接发布，不再整份深拷贝。
	err = sm.withConversation(ctx, next.ConversationID, func() error {
		lockErr := sm.mu.LockContext(ctx)
		if lockErr != nil {
			return lockErr
		}
		defer sm.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		alias := ""
		if sm.registry != nil && next.ConversationID != "" && responseID != "" {
			alias = conversation.ResponseAliasKey(responseID)
		}
		if sm.store != nil {
			commitErr := sm.store.commit(ctx, &next, write, current.Version, replace, responseID, owner, alias)
			if commitErr != nil {
				return commitErr
			}
		} else {
			cached := sm.sessions[current.ID]
			if cached == nil {
				return fmt.Errorf("会话已删除")
			}
			if _, exists := sm.responseMapping[responseID]; responseID != "" && exists {
				return fmt.Errorf("response ID 已存在，拒绝覆盖历史归属")
			}
			if cached.Version != current.Version {
				id, err := generateID("sess")
				if err != nil {
					return err
				}
				next.ID = id
			}
		}
		if replace {
			sm.forgetSessionResponsesLocked(next.ID)
		}
		if cacheHistory {
			sm.cacheSizedSessionLocked(&next, size+len(next.ID)-originalIDBytes)
			if responseID != "" {
				sm.setResponseMappingLocked(responseID, responseReference{SessionID: next.ID, Owner: owner, Boundary: boundaryOf(&next)})
			}
		} else {
			sm.removeCachedSessionLocked(next.ID)
		}
		sm.pruneCacheLocked("")
		return nil
	})
	return err
}

func (sm *SessionManager) cleanupLoop() {
	defer close(sm.doneCh)
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	lastCleanup := time.Now()
	for {
		select {
		case now := <-ticker.C:
			if now.Sub(lastCleanup) < sm.cleanupInterval() {
				continue
			}
			sm.cleanup()
			lastCleanup = now
		case <-sm.stopCh:
			return
		}
	}
}
func (sm *SessionManager) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sm.mu.Lock()
	defer sm.mu.Unlock()
	var removed []string
	if sm.store != nil {
		var cutoff time.Time
		if sm.maxAge > 0 {
			cutoff = time.Now().Add(-sm.maxAge)
		}
		var err error
		removed, err = sm.store.prune(ctx, cutoff, sm.maxMessages, sm.maxTokens, sm.activeIDsLocked())
		if err != nil {
			log.Printf("[Session-Cleanup] 清理失败: %v", err)
			return
		}
	} else {
		for id, current := range sm.sessions {
			if sm.active[id] == 0 && (current.Version == 0 && len(current.Messages) == 0 || sm.expired(current) || sm.maxMessages > 0 && len(current.Messages) > sm.maxMessages || sm.maxTokens > 0 && current.TotalTokens > sm.maxTokens) {
				removed = append(removed, id)
			}
		}
	}
	for _, id := range removed {
		sm.removeCachedSessionLocked(id)
	}
	sm.evictIdleCacheLocked(time.Now())
}
func generateID(prefix string) (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("生成会话 ID 失败: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(bytes), nil
}
