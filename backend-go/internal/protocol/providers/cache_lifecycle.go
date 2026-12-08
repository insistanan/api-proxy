package providers

import (
	"strings"
)

func ClearConversationCaches(id string) {
	defaultGeminiShadowStore.clearConversation(id)
	reasoningCache.clearConversation(id)
}

func (s *geminiShadowStore) clearConversation(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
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
