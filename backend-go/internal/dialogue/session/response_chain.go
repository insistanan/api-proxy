package session

import (
	"sync"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamcontrol"
)

// ResponseChainState 记录 Messages→Responses 链式上下文状态。
// 注意：OpenAI 官方文档明确 previous_response_id 链上的历史 input 仍会计费；
// 本能力主要用于减少重复传输与提升上游缓存亲和，不是“免费上下文”。
type ResponseChainState = upstreamcontrol.ResponseChainState

// ResponseChainManager 按 conversationID 保存最近一次成功的 Responses 链状态。
type ResponseChainManager struct {
	mu     sync.RWMutex
	items  map[string]*ResponseChainState
	ttl    time.Duration
	timers map[string]*time.Timer
}

var defaultResponseChainManager = NewResponseChainManager(30 * time.Minute)

// DefaultResponseChainManager 返回进程级默认管理器。
func DefaultResponseChainManager() *ResponseChainManager {
	return defaultResponseChainManager
}

// NewResponseChainManager 创建链式上下文管理器。
func NewResponseChainManager(ttl time.Duration) *ResponseChainManager {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return &ResponseChainManager{
		items:  make(map[string]*ResponseChainState),
		timers: make(map[string]*time.Timer),
		ttl:    ttl,
	}
}

// Get 获取会话链状态。
func (manager *ResponseChainManager) Get(conversationID string) (*ResponseChainState, bool) {
	if manager == nil || conversationID == "" {
		return nil, false
	}
	manager.mu.RLock()
	state, exists := manager.items[conversationID]
	if !exists || state == nil {
		manager.mu.RUnlock()
		return nil, false
	}
	if time.Since(state.UpdatedAt) <= manager.ttl {
		copied := *state
		manager.mu.RUnlock()
		return &copied, true
	}
	manager.mu.RUnlock()

	manager.mu.Lock()
	defer manager.mu.Unlock()
	state, exists = manager.items[conversationID]
	if !exists || state == nil {
		return nil, false
	}
	if time.Since(state.UpdatedAt) > manager.ttl {
		manager.clearLocked(conversationID)
		return nil, false
	}
	copied := *state
	return &copied, true
}

// Set 保存会话链状态。
func (manager *ResponseChainManager) Set(conversationID string, state ResponseChainState) {
	if manager == nil || conversationID == "" || state.ResponseID == "" {
		return
	}
	state.UpdatedAt = time.Now()
	manager.mu.Lock()
	manager.clearLocked(conversationID)
	// 缓存均可由完整请求重建，容量压力只淘汰优化状态。
	if len(manager.items) >= 1024 {
		oldestID := ""
		var oldest time.Time
		for id, entry := range manager.items {
			if oldestID == "" || entry.UpdatedAt.Before(oldest) {
				oldestID, oldest = id, entry.UpdatedAt
			}
		}
		manager.clearLocked(oldestID)
	}
	manager.items[conversationID] = &state
	manager.timers[conversationID] = time.AfterFunc(manager.ttl, func() {
		manager.mu.Lock()
		defer manager.mu.Unlock()
		if manager.items[conversationID] == &state {
			manager.clearLocked(conversationID)
		}
	})
	manager.mu.Unlock()
}

// Clear 清除会话链状态（例如 previous_response_id 失效时回退全量上下文）。
func (manager *ResponseChainManager) Clear(conversationID string) {
	if manager == nil || conversationID == "" {
		return
	}
	manager.mu.Lock()
	manager.clearLocked(conversationID)
	manager.mu.Unlock()
}

// ClearAll 清除全部进程内 Responses 链状态。
func (manager *ResponseChainManager) ClearAll() {
	if manager == nil {
		return
	}
	manager.mu.Lock()
	for id := range manager.items {
		manager.clearLocked(id)
	}
	manager.items = make(map[string]*ResponseChainState)
	manager.mu.Unlock()
}

func (manager *ResponseChainManager) clearLocked(id string) {
	if timer := manager.timers[id]; timer != nil {
		timer.Stop()
		delete(manager.timers, id)
	}
	delete(manager.items, id)
}
