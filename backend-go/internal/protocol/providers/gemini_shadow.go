package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

const geminiSynthesizedIDPrefix = "gemini_synth_"

type GeminiShadowToolCall struct {
	ID               string
	Name             string
	Args             interface{}
	ThoughtSignature string
}

type GeminiShadowTurn struct {
	AssistantContent map[string]interface{}
	ToolCalls        []GeminiShadowToolCall
}

type GeminiShadowSnapshot struct {
	ProviderID string
	SessionID  string
	Turns      []GeminiShadowTurn
}

type geminiShadowKey struct {
	ProviderID string
	SessionID  string
}

type geminiShadowShard struct {
	sync.Mutex
	// 当前操作由分片锁串行化；以下失效标记只在 store.mu 下访问。
	sessionID   string
	invalidated bool
}

// GeminiShadowStore 由应用拥有；分片锁串行同一目标会话，元数据锁不覆盖存储与解码。
type GeminiShadowStore struct {
	lifecycle   sync.RWMutex
	shards      [64]geminiShadowShard
	closed      bool
	mu          sync.Mutex
	maxSessions int
	maxBytes    int
	idleTTL     time.Duration
	usedBytes   int
	order       []geminiShadowKey
	sessions    map[geminiShadowKey][]json.RawMessage
	lastAccess  map[geminiShadowKey]time.Time
	idleTimer   *time.Timer
	persistence GeminiShadowPersistence
}

// GeminiShadowPersistence 由会话存储实现；删除和 TTL 通过对话外键统一清理。
type GeminiShadowPersistence interface {
	LoadGeminiShadows(context.Context, string, string) ([]json.RawMessage, error)
	AppendGeminiShadow(context.Context, string, string, json.RawMessage) error
}

// 签名历史落库，内存只保留有界热会话，关闭后禁止继续访问存储。
func NewGeminiShadowStore(persistence GeminiShadowPersistence) *GeminiShadowStore {
	s := newGeminiShadowStore(64, 4<<20, 15*time.Minute)
	s.persistence = persistence
	return s
}

func (s *GeminiShadowStore) Close() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.clearConversationLocked("")
	return nil
}

// 分片数量固定，避免为每次调用分配锁或维护无界会话锁表。
func (s *GeminiShadowStore) shard(key geminiShadowKey) *geminiShadowShard {
	var hash uint64 = 14695981039346656037
	for i := 0; i < len(key.ProviderID); i++ {
		hash = (hash ^ uint64(key.ProviderID[i])) * 1099511628211
	}
	for i := 0; i < len(key.SessionID); i++ {
		hash = (hash ^ uint64(key.SessionID[i])) * 1099511628211
	}
	return &s.shards[hash%uint64(len(s.shards))]
}

func newGeminiShadowStore(maxSessions, maxBytes int, idleTTL ...time.Duration) *GeminiShadowStore {
	ttl := time.Duration(0)
	if len(idleTTL) > 0 {
		ttl = idleTTL[0]
	}
	return &GeminiShadowStore{
		maxSessions: maxSessions, maxBytes: maxBytes, idleTTL: ttl,
		sessions:   make(map[geminiShadowKey][]json.RawMessage),
		lastAccess: make(map[geminiShadowKey]time.Time),
	}
}

func (s *GeminiShadowStore) Get(ctx context.Context, providerID string, sessionID string) (GeminiShadowSnapshot, error) {
	if providerID == "" || sessionID == "" {
		return GeminiShadowSnapshot{}, nil
	}
	if s == nil {
		return GeminiShadowSnapshot{}, fmt.Errorf("Gemini 签名缓存未初始化")
	}
	s.lifecycle.RLock()
	defer s.lifecycle.RUnlock()
	key := geminiShadowKey{ProviderID: providerID, SessionID: sessionID}
	gate := s.shard(key)
	gate.Lock()
	defer gate.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return GeminiShadowSnapshot{}, fmt.Errorf("Gemini 签名缓存已关闭")
	}
	s.evictExpiredLocked(time.Now())
	gate.sessionID, gate.invalidated = sessionID, false
	encoded, found := s.sessions[key]
	s.mu.Unlock()
	if !found && s.persistence != nil {
		var err error
		encoded, err = s.persistence.LoadGeminiShadows(ctx, providerID, sessionID)
		if err != nil {
			return GeminiShadowSnapshot{}, fmt.Errorf("恢复 Gemini 签名失败: %w", err)
		}
	}
	turns := make([]GeminiShadowTurn, len(encoded))
	for i, data := range encoded {
		if err := json.Unmarshal(data, &turns[i]); err != nil {
			return GeminiShadowSnapshot{}, fmt.Errorf("解析 Gemini 签名失败: %w", err)
		}
	}
	s.mu.Lock()
	// 删除可与加载交错，但已失效的结果不能重新进入缓存。
	if !gate.invalidated && len(encoded) > 0 {
		if _, cached := s.sessions[key]; !cached {
			s.sessions[key] = encoded
			s.usedBytes += shadowBytes(key, encoded)
		}
		s.touchLocked(key)
		s.pruneLocked()
	}
	s.mu.Unlock()
	return GeminiShadowSnapshot{ProviderID: providerID, SessionID: sessionID, Turns: turns}, nil
}

func (s *GeminiShadowStore) Record(ctx context.Context, providerID string, sessionID string, turn GeminiShadowTurn) error {
	if providerID == "" || sessionID == "" || len(turn.AssistantContent) == 0 {
		return nil
	}
	if s == nil {
		return fmt.Errorf("Gemini 签名缓存未初始化")
	}
	encoded, err := json.Marshal(turn)
	if err != nil {
		return fmt.Errorf("编码 Gemini 签名失败: %w", err)
	}
	s.lifecycle.RLock()
	defer s.lifecycle.RUnlock()
	key := geminiShadowKey{ProviderID: providerID, SessionID: sessionID}
	gate := s.shard(key)
	gate.Lock()
	defer gate.Unlock()
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return fmt.Errorf("Gemini 签名缓存已关闭")
	}
	s.evictExpiredLocked(time.Now())
	gate.sessionID, gate.invalidated = sessionID, false
	s.mu.Unlock()
	if s.persistence != nil {
		if err := s.persistence.AppendGeminiShadow(ctx, providerID, sessionID, encoded); err != nil {
			return fmt.Errorf("保存 Gemini 签名失败: %w", err)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gate.invalidated {
		return nil
	}
	turns, loaded := s.sessions[key]
	// 未加载的完整历史留给下一次 Get，不能只缓存追加的一轮。
	if !loaded && s.persistence != nil {
		return nil
	}
	if !loaded {
		s.usedBytes += len(key.ProviderID) + len(key.SessionID) + 64
	}
	s.sessions[key] = append(turns, encoded)
	s.usedBytes += len(encoded) + 24
	s.touchLocked(key)
	s.pruneLocked()
	return nil
}

func (s *GeminiShadowStore) touchLocked(key geminiShadowKey) {
	for i, existing := range s.order {
		if existing == key {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
	s.order = append(s.order, key)
	if s.lastAccess == nil {
		s.lastAccess = make(map[geminiShadowKey]time.Time)
	}
	s.lastAccess[key] = time.Now()
	s.rescheduleIdleTimerLocked()
}

func (s *GeminiShadowStore) pruneLocked() {
	for len(s.order) > 0 && (len(s.order) > s.maxSessions || s.usedBytes > s.maxBytes) {
		oldest := s.order[0]
		s.order = s.order[1:]
		s.usedBytes -= shadowBytes(oldest, s.sessions[oldest])
		delete(s.sessions, oldest)
		delete(s.lastAccess, oldest)
	}
	s.rescheduleIdleTimerLocked()
}

func (s *GeminiShadowStore) evictExpiredLocked(now time.Time) {
	if s.idleTTL <= 0 || len(s.order) == 0 {
		return
	}
	cutoff := now.Add(-s.idleTTL)
	for len(s.order) > 0 {
		oldest := s.order[0]
		if accessed, ok := s.lastAccess[oldest]; ok && accessed.After(cutoff) {
			break
		}
		s.order = s.order[1:]
		s.usedBytes -= shadowBytes(oldest, s.sessions[oldest])
		delete(s.sessions, oldest)
		delete(s.lastAccess, oldest)
	}
	s.rescheduleIdleTimerLocked()
}

func (s *GeminiShadowStore) stopIdleTimerLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
}

func (s *GeminiShadowStore) rescheduleIdleTimerLocked() {
	if s.closed || s.idleTTL <= 0 || len(s.order) == 0 {
		s.stopIdleTimerLocked()
		return
	}
	wait := s.idleTTL
	if accessed, ok := s.lastAccess[s.order[0]]; ok {
		wait = time.Until(accessed.Add(s.idleTTL))
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
	}
	s.stopIdleTimerLocked()
	s.idleTimer = time.AfterFunc(wait, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.evictExpiredLocked(time.Now())
	})
}

func shadowBytes(key geminiShadowKey, turns []json.RawMessage) int {
	size := len(key.ProviderID) + len(key.SessionID) + 64
	for _, turn := range turns {
		size += len(turn) + 24
	}
	return size
}

func cloneMapStringInterface(in map[string]interface{}) map[string]interface{} {
	if in == nil {
		return nil
	}
	if cloned, ok := cloneInterface(in).(map[string]interface{}); ok {
		return cloned
	}
	out := make(map[string]interface{}, len(in))
	for k, v := range in {
		out[k] = cloneInterface(v)
	}
	return out
}

func cloneInterface(in interface{}) interface{} {
	switch v := in.(type) {
	case nil, string, bool, float64, json.Number:
		return v
	case map[string]interface{}:
		out := make(map[string]interface{}, len(v))
		for key, value := range v {
			out[key] = cloneInterface(value)
		}
		return out
	case []interface{}:
		out := make([]interface{}, len(v))
		for i := range v {
			out[i] = cloneInterface(v[i])
		}
		return out
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return v
		}
		var out interface{}
		if err := json.Unmarshal(data, &out); err != nil {
			return v
		}
		return out
	}
}
