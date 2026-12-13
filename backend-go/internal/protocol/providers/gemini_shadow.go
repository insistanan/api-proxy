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
	lifecycle sync.RWMutex
	shards    [64]geminiShadowShard
	closed    bool
	mu        sync.Mutex
	idleCache[geminiShadowKey, []json.RawMessage]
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
	return &GeminiShadowStore{idleCache: newIdleCache[geminiShadowKey, []json.RawMessage](maxSessions, maxBytes, idleTTL)}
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
	s.evictExpired(&s.mu, time.Now())
	gate.sessionID, gate.invalidated = sessionID, false
	var encoded []json.RawMessage
	entry, found := s.entries[key]
	if found {
		encoded = entry.value
	}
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
		if existing, cached := s.entries[key]; cached {
			s.remember(key, existing.value, existing.size, time.Now())
		} else {
			s.remember(key, encoded, shadowBytes(key, encoded), time.Now())
		}
		s.prune()
		s.schedule(&s.mu)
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
	s.evictExpired(&s.mu, time.Now())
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
	entry, loaded := s.entries[key]
	// 未加载的完整历史留给下一次 Get，不能只缓存追加的一轮。
	if !loaded && s.persistence != nil {
		return nil
	}
	var currentValue []json.RawMessage
	var currentSize int
	if loaded {
		currentValue = entry.value
		currentSize = entry.size
	} else {
		currentSize = shadowBytes(key, nil)
	}
	s.remember(key, append(currentValue, encoded), currentSize+len(encoded)+24, time.Now())
	s.prune()
	s.schedule(&s.mu)
	return nil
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
