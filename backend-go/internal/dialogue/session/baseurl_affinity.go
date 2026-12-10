package session

import (
	"log"
	"strings"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamreq"
)

// BaseURLAffinityManager 按 conversationID（必要时兼容旧 session key）记住最近成功的 BaseURL。
type BaseURLAffinityManager struct {
	store *affinityStore[string]
}

func NewBaseURLAffinityManager() *BaseURLAffinityManager {
	return newBaseURLAffinityManagerWithTTL(0)
}

func newBaseURLAffinityManagerWithTTL(ttl time.Duration) *BaseURLAffinityManager {
	return &BaseURLAffinityManager{store: newAffinityStore[string](ttl, func(count int, _ time.Duration) {
		log.Printf("[BaseURL-Affinity] cleaned %d expired entries", count)
	})}
}

func (manager *BaseURLAffinityManager) GetPreferredBaseURL(sessionKey string) (string, bool) {
	if manager == nil || manager.store == nil || sessionKey == "" {
		return "", false
	}
	if value, ok := manager.store.get(sessionKey); ok && value != "" {
		return value, true
	}
	return "", false
}

func (manager *BaseURLAffinityManager) SetPreferredBaseURL(sessionKey, baseURL string) {
	if manager == nil || sessionKey == "" || baseURL == "" ||
		len(sessionKey) > maxAffinityFieldBytes || len(baseURL) > maxAffinityFieldBytes {
		return
	}
	previous, existed := manager.store.set(strings.Clone(sessionKey), strings.Clone(baseURL))
	if affinityDebug {
		if !existed {
			log.Printf("[BaseURL-Affinity] session %s sticky %s", maskSessionKey(sessionKey), upstreamreq.RedactURL(baseURL))
		} else if previous != baseURL {
			log.Printf("[BaseURL-Affinity] session %s: %s -> %s", maskSessionKey(sessionKey), upstreamreq.RedactURL(previous), upstreamreq.RedactURL(baseURL))
		}
	}
}

func (manager *BaseURLAffinityManager) Cleanup() int {
	if manager == nil || manager.store == nil {
		return 0
	}
	return manager.store.cleanup()
}

func (manager *BaseURLAffinityManager) Stop() {
	if manager != nil && manager.store != nil {
		manager.store.stopAndWait()
	}
}
