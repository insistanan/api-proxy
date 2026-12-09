package providers

import (
	"strings"
)

func ClearReasoningCache(id string) {
	reasoningCache.clearConversation(id)
}

func (s *GeminiShadowStore) ClearConversation(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearConversationLocked(id)
}

func (s *GeminiShadowStore) clearConversationLocked(id string) {
	// 删除不能等待分片锁：持久层的会话删除租约可能正等待在途访问退出。
	for i := range s.shards {
		if id == "" || s.shards[i].sessionID == id {
			s.shards[i].invalidated = true
		}
	}
	kept := s.order[:0]
	for _, key := range s.order {
		if id == "" || key.SessionID == id {
			s.usedBytes -= shadowBytes(key, s.sessions[key])
			delete(s.sessions, key)
			delete(s.lastAccess, key)
		} else {
			kept = append(kept, key)
		}
	}
	s.order = kept
	s.rescheduleIdleTimerLocked()
}

func (c *reasoningContentCache) clearConversation(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := reasoningFingerprint(id) + ":"
	kept := c.order[:0]
	for _, key := range c.order {
		if id == "" || strings.HasPrefix(key, prefix) {
			c.usedBytes -= len(key) + len(c.entries[key])
			delete(c.entries, key)
			delete(c.lastAccess, key)
		} else {
			kept = append(kept, key)
		}
	}
	c.order = kept
	c.rescheduleIdleTimerLocked()
}
