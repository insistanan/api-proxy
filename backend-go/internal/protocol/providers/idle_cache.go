package providers

import (
	"slices"
	"sync"
	"time"
)

type idleCacheEntry[V any] struct {
	value    V
	size     int
	accessed time.Time
}

// idleCache is guarded by its owner's lock. Persistence and key policy stay with the owner.
type idleCache[K comparable, V any] struct {
	entries    map[K]idleCacheEntry[V]
	order      []K
	maxEntries int
	maxBytes   int
	usedBytes  int
	idleTTL    time.Duration
	idleTimer  *time.Timer
	deadline   time.Time
	generation uint64
}

func newIdleCache[K comparable, V any](maxEntries, maxBytes int, ttl []time.Duration) idleCache[K, V] {
	c := idleCache[K, V]{entries: make(map[K]idleCacheEntry[V]), maxEntries: maxEntries, maxBytes: maxBytes}
	if len(ttl) > 0 {
		c.idleTTL = ttl[0]
	}
	return c
}

func (c *idleCache[K, V]) remember(key K, value V, size int, now time.Time) {
	c.usedBytes += size - c.entries[key].size
	c.entries[key] = idleCacheEntry[V]{value: value, size: size, accessed: now}
	if i := slices.Index(c.order, key); i >= 0 {
		copy(c.order[i:], c.order[i+1:])
		c.order[len(c.order)-1] = key
		return
	}
	c.order = append(c.order, key)
}

func (c *idleCache[K, V]) drop(key K) {
	c.usedBytes -= c.entries[key].size
	delete(c.entries, key)
}

func (c *idleCache[K, V]) dropFirst() {
	c.drop(c.order[0])
	var zero K
	c.order[0] = zero
	c.order = c.order[1:]
}

func (c *idleCache[K, V]) dropMatching(match func(K) bool) {
	kept := c.order[:0]
	for _, key := range c.order {
		if match(key) {
			c.drop(key)
		} else {
			kept = append(kept, key)
		}
	}
	clear(c.order[len(kept):])
	c.order = kept
}

func (c *idleCache[K, V]) prune() (evicted int) {
	for len(c.order) > 0 && (len(c.order) > c.maxEntries || c.usedBytes > c.maxBytes) {
		c.dropFirst()
		evicted++
	}
	return evicted
}

func (c *idleCache[K, V]) evictExpired(mu *sync.Mutex, now time.Time) {
	if c.idleTTL > 0 {
		cutoff := now.Add(-c.idleTTL)
		for len(c.order) > 0 && !c.entries[c.order[0]].accessed.After(cutoff) {
			c.dropFirst()
		}
	}
	c.schedule(mu)
}

func (c *idleCache[K, V]) stop() {
	if c.idleTimer != nil {
		c.idleTimer.Stop()
		c.idleTimer = nil
		c.generation++
	}
}

func (c *idleCache[K, V]) schedule(mu *sync.Mutex) {
	if c.idleTTL <= 0 || len(c.order) == 0 {
		c.stop()
		return
	}
	next := c.entries[c.order[0]].accessed.Add(c.idleTTL)
	if c.idleTimer != nil && c.deadline.Equal(next) {
		return
	}
	c.stop()
	c.deadline = next
	generation := c.generation
	c.idleTimer = time.AfterFunc(max(time.Millisecond, time.Until(next)), func() {
		mu.Lock()
		defer mu.Unlock()
		if c.generation == generation {
			c.idleTimer = nil
			c.evictExpired(mu, time.Now())
		}
	})
}
