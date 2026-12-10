package session

import (
	"os"
	"sync"
	"time"
)

// 亲和是可丢弃提示。条数与单条长度共同限制驻留内存，不拒绝正常代理请求。
const maxAffinityEntries = 4096
const maxAffinityFieldBytes = 4096

var affinityDebug = os.Getenv("AFFINITY_DEBUG") == "true"

type affinityEntry[T any] struct {
	value T
	used  time.Time
}

type affinityStore[T any] struct {
	mu         sync.RWMutex
	entries    map[string]affinityEntry[T]
	ttl        time.Duration
	onExpired  func(int, time.Duration)
	stop, done chan struct{}
	stopOnce   sync.Once
}

func newAffinityStore[T any](ttl time.Duration, onExpired func(int, time.Duration)) *affinityStore[T] {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	store := &affinityStore[T]{
		entries: make(map[string]affinityEntry[T]),
		ttl:     ttl, onExpired: onExpired,
		stop: make(chan struct{}), done: make(chan struct{}),
	}
	go store.cleanPeriodically()
	return store
}

func (s *affinityStore[T]) get(key string) (T, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.entries[key]
	return entry.value, ok && time.Since(entry.used) <= s.ttl
}

func (s *affinityStore[T]) set(key string, value T) (T, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, exists := s.entries[key]
	if !exists && len(s.entries) >= maxAffinityEntries {
		var oldestKey string
		var oldest time.Time
		for candidate, entry := range s.entries {
			if oldest.IsZero() || entry.used.Before(oldest) {
				oldestKey, oldest = candidate, entry.used
			}
		}
		delete(s.entries, oldestKey)
	}
	s.entries[key] = affinityEntry[T]{value: value, used: time.Now()}
	return previous.value, exists
}

func (s *affinityStore[T]) remove(match func(string, affinityEntry[T]) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := 0
	for key, entry := range s.entries {
		if match(key, entry) {
			delete(s.entries, key)
			count++
		}
	}
	return count
}

func (s *affinityStore[T]) cleanup() int {
	now := time.Now()
	count := s.remove(func(_ string, entry affinityEntry[T]) bool { return now.Sub(entry.used) > s.ttl })
	if affinityDebug && count > 0 {
		s.onExpired(count, s.ttl)
	}
	return count
}

func (s *affinityStore[T]) cleanPeriodically() {
	defer close(s.done)
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.cleanup()
		case <-s.stop:
			return
		}
	}
}

func (s *affinityStore[T]) stopAndWait() {
	s.stopOnce.Do(func() { close(s.stop) })
	<-s.done
}
