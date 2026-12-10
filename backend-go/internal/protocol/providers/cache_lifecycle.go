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
	s.dropMatching(func(key geminiShadowKey) bool { return id == "" || key.SessionID == id })
	s.schedule(&s.mu)
}

func (c *reasoningContentCache) clearConversation(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := reasoningFingerprint(id) + ":"
	c.dropMatching(func(key string) bool { return id == "" || strings.HasPrefix(key, prefix) })
	c.schedule(&c.mu)
}
