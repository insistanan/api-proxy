package providers

import (
	"sync"
	"time"
)

type idleCacheEntry[K comparable, V any] struct {
	key      K
	value    V
	size     int
	accessed time.Time
	prev     *idleCacheEntry[K, V]
	next     *idleCacheEntry[K, V]
}

// idleCache is guarded by its owner's lock. Persistence and key policy stay with the owner.
// 使用双向链表维护精确 LRU 顺序（head 为最久未访问，tail 为最新访问），所有插入/命中/淘汰均 O(1)。
type idleCache[K comparable, V any] struct {
	entries    map[K]*idleCacheEntry[K, V]
	head       *idleCacheEntry[K, V]
	tail       *idleCacheEntry[K, V]
	maxEntries int
	maxBytes   int
	usedBytes  int
	idleTTL    time.Duration
	idleTimer  *time.Timer
	deadline   time.Time
	generation uint64
}

func newIdleCache[K comparable, V any](maxEntries, maxBytes int, ttl []time.Duration) idleCache[K, V] {
	c := idleCache[K, V]{entries: make(map[K]*idleCacheEntry[K, V]), maxEntries: maxEntries, maxBytes: maxBytes}
	if len(ttl) > 0 {
		c.idleTTL = ttl[0]
	}
	return c
}

func (c *idleCache[K, V]) unlink(node *idleCacheEntry[K, V]) {
	if node.prev != nil {
		node.prev.next = node.next
	} else {
		c.head = node.next
	}
	if node.next != nil {
		node.next.prev = node.prev
	} else {
		c.tail = node.prev
	}
	node.prev = nil
	node.next = nil
}

func (c *idleCache[K, V]) pushTail(node *idleCacheEntry[K, V]) {
	node.prev = c.tail
	node.next = nil
	if c.tail != nil {
		c.tail.next = node
	} else {
		c.head = node
	}
	c.tail = node
}

func (c *idleCache[K, V]) remember(key K, value V, size int, now time.Time) {
	if node, exists := c.entries[key]; exists {
		c.usedBytes += size - node.size
		node.value = value
		node.size = size
		node.accessed = now
		if node != c.tail {
			c.unlink(node)
			c.pushTail(node)
		}
		return
	}
	node := &idleCacheEntry[K, V]{key: key, value: value, size: size, accessed: now}
	c.entries[key] = node
	c.usedBytes += size
	c.pushTail(node)
}

func (c *idleCache[K, V]) dropNode(node *idleCacheEntry[K, V]) {
	c.usedBytes -= node.size
	c.unlink(node)
	delete(c.entries, node.key)
}

func (c *idleCache[K, V]) dropFirst() {
	if c.head != nil {
		c.dropNode(c.head)
	}
}

func (c *idleCache[K, V]) dropMatching(match func(K) bool) {
	for node := c.head; node != nil; {
		next := node.next
		if match(node.key) {
			c.dropNode(node)
		}
		node = next
	}
}

func (c *idleCache[K, V]) prune() (evicted int) {
	for c.head != nil && (len(c.entries) > c.maxEntries || c.usedBytes > c.maxBytes) {
		c.dropFirst()
		evicted++
	}
	return evicted
}

func (c *idleCache[K, V]) evictExpired(mu *sync.Mutex, now time.Time) {
	if c.idleTTL > 0 {
		cutoff := now.Add(-c.idleTTL)
		for c.head != nil && !c.head.accessed.After(cutoff) {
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
	if c.idleTTL <= 0 || c.head == nil {
		c.stop()
		return
	}
	next := c.head.accessed.Add(c.idleTTL)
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
