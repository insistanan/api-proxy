// Package upstreamcontrol 管理 URL、实际协议和凭据组合的共享准入。
// 配置只更新规则；执行中的名额和 FIFO 队列不随热重载重建。
package upstreamcontrol

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

const (
	DefaultConcurrency = 5
	MaxQueue           = 3
	QueueTimeout       = 30 * time.Second
)

var (
	ErrQueueFull    = errors.New("上游共享队列已满（最多排队 3 个请求）")
	ErrQueueTimeout = errors.New("上游共享队列等待超过 30 秒")
	ErrRemoved      = errors.New("上游组合已从有效配置中移除")
	ErrCooldown     = errors.New("上游限流冷却超过剩余排队预算")
)

func IsAdmissionError(err error) bool {
	return errors.Is(err, ErrQueueFull) || errors.Is(err, ErrQueueTimeout) || errors.Is(err, ErrRemoved) || errors.Is(err, ErrCooldown)
}

type waiter struct {
	ignore429 bool
	ctx       context.Context
	deadline  time.Time
	ready     chan struct{}
	lease     *Lease
	err       error
}

type entry struct {
	limit          int
	running        int
	active         bool
	queue          []*waiter
	cooldown       time.Time
	protectedUntil time.Time // 与普通限流重叠时，跳过操作不能缩短这段等待。
	wake           *time.Timer
	backoff        rateLimitState
}

type Controller struct {
	mu      sync.Mutex
	entries map[Identity]*entry
	// queueTimeout 是等待名额的绝对上限；构造时取 QueueTimeout，测试可注入更短值。
	queueTimeout time.Duration
}

func NewController() *Controller {
	return &Controller{entries: make(map[Identity]*entry), queueTimeout: QueueTimeout}
}

// Reconcile 发布去重后的完整规则。删除再添加时仍复用未收尾的执行计数。
func (c *Controller) Reconcile(rules map[Identity]int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, state := range c.entries {
		limit, exists := rules[id]
		state.active = exists
		if exists {
			state.limit = limit
		}
		c.dispatchLocked(id, state)
		if !exists && state.running == 0 {
			delete(c.entries, id)
		}
	}
	for id, limit := range rules {
		if _, exists := c.entries[id]; !exists {
			c.entries[id] = &entry{limit: limit, active: true}
		}
	}
}

type Lease struct {
	once       sync.Once
	controller *Controller
	id         Identity
	state      *entry
	generation uint64
	recovering bool
	ignore429  bool
}

// 在分配名额时固定代次，排队唤醒后可能已经有其他请求收到了 429。
func (c *Controller) grantLocked(id Identity, state *entry) *Lease {
	state.running++
	return &Lease{
		controller: c, id: id, state: state,
		generation: state.backoff.generation, recovering: state.backoff.streak > 0,
	}
}

func (l *Lease) Release() {
	if l == nil {
		return
	}
	l.once.Do(func() {
		c := l.controller
		c.mu.Lock()
		defer c.mu.Unlock()
		l.state.running--
		if len(l.state.queue) > 0 || l.state.wake != nil {
			c.dispatchLocked(l.id, l.state)
		}
		if !l.state.active && l.state.running == 0 && c.entries[l.id] == l.state {
			delete(c.entries, l.id)
		}
	})
}

// Acquire 的三十秒截止只覆盖等待阶段，不改变上游请求的 context。
func (c *Controller) Acquire(ctx context.Context, id Identity) (*Lease, time.Duration, error) {
	return c.acquire(ctx, id, false)
}

func (c *Controller) acquire(ctx context.Context, id Identity, ignore429 bool) (*Lease, time.Duration, error) {
	if err := ctx.Err(); err != nil {
		return nil, 0, err
	}
	c.mu.Lock()
	state, exists := c.entries[id]
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, 0, err
	}
	if !exists || !state.active {
		c.mu.Unlock()
		return nil, 0, ErrRemoved
	}
	// 无排队、有余量且无冷却的常态快路径：不调用 time.Now() 也不执行 dispatchLocked。
	if len(state.queue) == 0 && state.running < state.limit && (ignore429 || state.cooldown.IsZero()) {
		lease := c.grantLocked(id, state)
		c.mu.Unlock()
		return lease, 0, nil
	}
	started := time.Now()
	// 先清除已经取消、过期的队首，再决定是否准入，后来者不能插队。
	if len(state.queue) > 0 || state.wake != nil {
		c.dispatchLocked(id, state)
	}
	if state.running < state.limit && (ignore429 || len(state.queue) == 0 && !started.Before(state.cooldown)) {
		if !ignore429 {
			state.cooldown = time.Time{}
		}
		lease := c.grantLocked(id, state)
		c.mu.Unlock()
		return lease, 0, nil
	}
	deadline := c.queueDeadline(ctx, started)
	if !ignore429 && !state.cooldown.Before(deadline) {
		err := admissionError(ErrCooldown, state, started)
		c.mu.Unlock()
		return nil, time.Since(started), err
	}
	if len(state.queue) >= MaxQueue {
		err := admissionError(ErrQueueFull, state, started)
		c.mu.Unlock()
		return nil, 0, err
	}
	w := &waiter{ctx: ctx, ignore429: ignore429, deadline: deadline, ready: make(chan struct{})}
	state.queue = append(state.queue, w)
	c.dispatchLocked(id, state)
	c.mu.Unlock()
	timer := time.NewTimer(time.Until(w.deadline))
	defer timer.Stop()
	var waitErr error
	select {
	case <-w.ready:
	case <-ctx.Done():
		waitErr = ctx.Err()
	case <-timer.C:
		waitErr = ErrQueueTimeout
	}
	c.mu.Lock()
	// 同时获得名额和取消时，以取消优先；已分配的名额恰好归还一次。
	if err := ctx.Err(); err != nil {
		waitErr = err
	}
	if waitErr == nil {
		waitErr = w.err
	}
	if waitErr != nil {
		if w.lease != nil {
			state.running--
		} else {
			for i, queued := range state.queue {
				if queued == w {
					state.queue = slices.Delete(state.queue, i, i+1)
					break
				}
			}
		}
		c.dispatchLocked(id, state)
		if IsAdmissionError(waitErr) {
			waitErr = admissionError(waitErr, state, started)
		}
		if !state.active && state.running == 0 && c.entries[id] == state {
			delete(c.entries, id)
		}
		c.mu.Unlock()
		return nil, time.Since(started), waitErr
	}
	c.mu.Unlock()
	return w.lease, time.Since(started), nil
}

func (c *Controller) dispatchLocked(id Identity, state *entry) {
	if state.wake != nil {
		state.wake.Stop()
		state.wake = nil
	}
	now := time.Now()
	// 扫描整个小队列，让已取消的非队首请求也立即失去占位。
	kept := state.queue[:0]
	for _, w := range state.queue {
		err := w.ctx.Err()
		if err == nil && !state.active {
			err = ErrRemoved
		}
		if err == nil && !now.Before(w.deadline) {
			err = ErrQueueTimeout
		}
		if err == nil && !w.ignore429 && !state.cooldown.Before(w.deadline) {
			err = ErrCooldown
		}
		if err != nil {
			w.err = err
			close(w.ready)
		} else if state.running < state.limit && (w.ignore429 || !now.Before(state.cooldown)) {
			// 只在当前可放行的请求中按 FIFO 分配，不能清掉其他渠道的等待。
			w.lease = c.grantLocked(id, state)
			close(w.ready)
		} else {
			kept = append(kept, w)
		}
	}
	clear(state.queue[len(kept):])
	state.queue = kept
	if now.Before(state.cooldown) && state.active && len(state.queue) > 0 {
		state.wake = time.AfterFunc(time.Until(state.cooldown), func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.entries[id] == state {
				c.dispatchLocked(id, state)
			}
		})
	}
	if len(state.queue) == 0 {
		state.queue = nil
	}
}

// CoolDown 只延长指定组合的冷却；不会把供应商要求的等待缩短。
func (c *Controller) CoolDown(id Identity, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if state := c.entries[id]; state != nil {
		c.extendCooldownLocked(id, state, until, "manual")
	}
}
