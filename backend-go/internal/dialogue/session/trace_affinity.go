package session

import (
	"log"
	"strings"
	"time"
)

const defaultTraceAffinityKind = "messages"

// TraceAffinityManager 按协议与会话记住上次成功的渠道。
type TraceAffinityManager struct {
	store *affinityStore[int]
}

func NewTraceAffinityManager() *TraceAffinityManager {
	return newTraceAffinityManagerWithTTL(0)
}

func newTraceAffinityManagerWithTTL(ttl time.Duration) *TraceAffinityManager {
	return &TraceAffinityManager{store: newAffinityStore[int](ttl, func(count int, ttl time.Duration) {
		log.Printf("[Affinity-Cleanup] 清理了 %d 条过期会话亲和记录 (TTL: %v)", count, ttl)
	})}
}

func (m *TraceAffinityManager) GetPreferredChannelForKind(kind, conversationID string) (int, bool) {
	if conversationID != "" && m.store != nil {
		if index, ok := m.store.get(traceAffinityKey(kind, conversationID)); ok {
			return index, true
		}
	}
	return -1, false
}

func (m *TraceAffinityManager) SetPreferredChannelForKind(kind, conversationID string, channelIndex int) {
	if conversationID == "" {
		return
	}
	key := traceAffinityKey(kind, conversationID)
	if len(key) > maxAffinityFieldBytes {
		return
	}
	previous, existed := m.store.set(key, channelIndex)
	if affinityDebug {
		if !existed {
			log.Printf("[Affinity-Set] 新建 %s 会话亲和: %s -> 渠道[%d]", normalizedAffinityKind(kind), maskSessionKey(conversationID), channelIndex)
		} else if previous != channelIndex {
			log.Printf("[Affinity-Set] %s 会话亲和变更: %s -> 渠道[%d] (原渠道[%d])", normalizedAffinityKind(kind), maskSessionKey(conversationID), channelIndex, previous)
		}
	}
}

func normalizedAffinityKind(kind string) string {
	kind = strings.TrimSpace(strings.ToLower(kind))
	if kind == "" {
		return defaultTraceAffinityKind
	}
	return kind
}

func traceAffinityKey(kind, conversationID string) string {
	return normalizedAffinityKind(kind) + "\x00" + conversationID
}

func (m *TraceAffinityManager) RemoveByChannelForKind(kind string, channelIndex int) {
	prefix := traceAffinityKey(kind, "")
	removed := m.store.remove(func(key string, entry affinityEntry[int]) bool {
		return strings.HasPrefix(key, prefix) && entry.value == channelIndex
	})
	if affinityDebug && removed > 0 {
		log.Printf("[Affinity-RemoveByChannel] %s 渠道[%d]被移除，清理了 %d 条亲和记录", normalizedAffinityKind(kind), channelIndex, removed)
	}
}

func (m *TraceAffinityManager) Cleanup() int { return m.store.cleanup() }
func (m *TraceAffinityManager) Stop()        { m.store.stopAndWait() }

func (m *TraceAffinityManager) SizeForKind(kind string) int {
	prefix := traceAffinityKey(kind, "")
	m.store.mu.RLock()
	defer m.store.mu.RUnlock()
	count := 0
	for key := range m.store.entries {
		if strings.HasPrefix(key, prefix) {
			count++
		}
	}
	return count
}

func (m *TraceAffinityManager) GetTTL() time.Duration { return m.store.ttl }

// maskSessionKey 掩码亲和键（保护隐私）。
// 使用 rune 切片确保 UTF-8 安全
func maskSessionKey(sessionKey string) string {
	if sessionKey == "" {
		return "***"
	}
	runes := []rune(sessionKey)
	n := len(runes)
	switch {
	case n <= 4:
		return string(runes[:1]) + "***"
	case n <= 8:
		return string(runes[:2]) + "***" + string(runes[n-1:])
	case n <= 16:
		return string(runes[:3]) + "***" + string(runes[n-2:])
	default:
		return string(runes[:8]) + "***" + string(runes[n-4:])
	}
}
