package upstreamcontrol

import (
	"context"
	"math/rand/v2"
	"net/http"
	"time"

	"insistanan/api-proxy/internal/infra/upstreamreq"
)

const rateLimitResetAfter = 5 * time.Minute

type rateLimitState struct {
	generation uint64
	streak     int
	last       time.Time
	source     string
}

// RecordResponse 在释放名额前登记响应。同批并发只递增一次，迟到的成功不能清除后续限流。
func (l *Lease) RecordResponse(status int, header http.Header) {
	if l == nil {
		return
	}
	if status != http.StatusTooManyRequests && (!l.recovering || status < 200 || status >= 300) {
		return
	}
	c := l.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	state := l.state
	b := &state.backoff
	if status != http.StatusTooManyRequests {
		if l.generation == b.generation {
			b.streak = 0
		}
		return
	}
	now := time.Now()
	until, explicit := upstreamreq.ParseRetryAfter(header.Get("Retry-After"), now)
	if l.generation == b.generation {
		if now.Sub(b.last) >= rateLimitResetAfter {
			b.streak = 0
		}
		b.generation++
		b.streak++
		b.last = now
	} else if !explicit {
		// 同批其余请求只接受上游明确要求的更长等待。
		return
	}
	source := "retry_after"
	if !explicit {
		base := time.Second << min(b.streak-1, 5)
		until = now.Add(base + time.Duration(rand.Int64N(int64(base/2)+1)))
		source = "backoff"
	}
	c.extendCooldownLocked(l.id, state, until, source)
}

func (c *Controller) extendCooldownLocked(id Identity, state *entry, until time.Time, source string) {
	if !state.cooldown.Before(until) {
		return
	}
	state.cooldown = until
	state.backoff.source = source
	c.dispatchLocked(id, state)
}

// Cooldown 是本次重试决策使用的共享状态，不携带上游凭据。
type Cooldown struct {
	Until         time.Time
	Source        string
	Streak        int
	Removed       bool
	ExceedsBudget bool
}

func (c *Controller) queueDeadline(ctx context.Context, started time.Time) time.Time {
	deadline := started.Add(c.queueTimeout)
	if until, ok := ctx.Deadline(); ok && until.Before(deadline) {
		return until
	}
	return deadline
}

// RetryCooldown 只预判冷却是否超出等待预算，实际发送仍须经过 FIFO 准入。
func (c *Controller) RetryCooldown(ctx context.Context, id Identity) Cooldown {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.entries[id]
	if state == nil {
		return Cooldown{Removed: true}
	}
	return Cooldown{
		Until:         state.cooldown,
		Source:        state.backoff.source,
		Streak:        state.backoff.streak,
		Removed:       !state.active,
		ExceedsBudget: !state.cooldown.Before(c.queueDeadline(ctx, time.Now())),
	}
}

// Cooldowns 返回仍生效的共享冷却快照，供观测读取；历史日志不能替代当前准入状态。
func (c *Controller) Cooldowns() map[Identity]time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	result := make(map[Identity]time.Time)
	for id, state := range c.entries {
		if state.active && state.cooldown.After(now) {
			result[id] = state.cooldown
		}
	}
	return result
}
