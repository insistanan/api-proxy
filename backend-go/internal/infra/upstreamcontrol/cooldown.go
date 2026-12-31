package upstreamcontrol

import (
	"context"
	cryptorand "crypto/rand"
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
	retryAfter time.Time
	source     string
	cooldownID string
}

// RecordResponse 在释放名额前登记响应；429 默认为已识别的普通限流。
func (l *Lease) RecordResponse(status int, header http.Header) {
	if l == nil {
		return
	}
	if status == http.StatusTooManyRequests {
		l.RecordRateLimit(header.Get("Retry-After"), time.Now(), false)
		return
	}
	if l.ignore429 || !l.recovering || status < 200 || status >= 300 {
		return
	}
	l.controller.mu.Lock()
	defer l.controller.mu.Unlock()
	if b := &l.state.backoff; l.generation == b.generation {
		b.streak = 0
	}
}

// RecordRateLimit 按响应头到达时间计时，模型满载或未分类时保留完整等待。
func (l *Lease) RecordRateLimit(retryAfter string, now time.Time, preserveWait bool) {
	if l == nil || l.ignore429 {
		return
	}
	until, explicit := upstreamreq.ParseRetryAfter(retryAfter, now)
	c := l.controller
	c.mu.Lock()
	defer c.mu.Unlock()
	state := l.state
	b := &state.backoff
	// 手动放行后，仍在途的同批请求也可能率先报告下一次限流。
	if l.generation == b.generation || b.source == "skipped" {
		if now.Sub(b.last) >= rateLimitResetAfter {
			b.streak = 0
		}
		b.generation++
		b.streak++
		b.last = now
		b.retryAfter = time.Time{}
	} else if !explicit {
		// 同批其余请求只接受上游明确要求的更长等待。
		return
	}
	source := "retry_after"
	if !explicit {
		source = "backoff"
		base := time.Second << min(b.streak-1, 5)
		until = now.Add(base + time.Duration(rand.Int64N(int64(base/2)+1)))
	} else if !preserveWait {
		if until.After(b.retryAfter) {
			b.retryAfter = until
		}
		until = now.Add(until.Sub(now) / 10)
		source = "retry_after_scaled"
	}
	if preserveWait && until.After(state.protectedUntil) {
		state.protectedUntil = until
	}
	c.extendCooldownLocked(l.id, state, until, source)
}

func (c *Controller) extendCooldownLocked(id Identity, state *entry, until time.Time, source string) {
	if !state.cooldown.Before(until) {
		return
	}
	state.cooldown = until
	state.backoff.source = source
	// 在进入可跳过冷却时生成一次性令牌，避免用密钥指纹或可重复的截止时间定位冷却，同时保持 State 纯只读。
	if until.After(state.protectedUntil) {
		state.backoff.cooldownID = cryptorand.Text()
	} else {
		state.backoff.cooldownID = ""
	}
	c.dispatchLocked(id, state)
}

func (state *entry) canSkipCooldown(now time.Time) bool {
	return state.cooldown.After(now) && state.cooldown.After(state.protectedUntil)
}

// SkipCooldown 只解除管理台看到的那一轮，不重置连续限流次数，也不绕过 FIFO 和并发上限。
func (c *Controller) SkipCooldown(cooldownID string) bool {
	if cooldownID == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	for id, state := range c.entries {
		if state.backoff.cooldownID != cooldownID || !state.active || !state.canSkipCooldown(now) {
			continue
		}
		state.cooldown = time.Time{}
		state.backoff.cooldownID = ""
		state.backoff.retryAfter = time.Time{}
		state.backoff.source = "skipped"
		if state.protectedUntil.After(now) {
			state.cooldown = state.protectedUntil
			state.backoff.source = "protected"
		}
		c.dispatchLocked(id, state)
		return true
	}
	return false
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
func (c *Controller) RetryCooldown(ctx context.Context, id Identity, ignore429 bool) Cooldown {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.entries[id]
	if state == nil {
		return Cooldown{Removed: true}
	}
	if ignore429 {
		return Cooldown{Removed: !state.active, Source: "ignored"}
	}
	now := time.Now()
	retryAt := state.cooldown
	// 缩短冷却不应把原本超预算的长限流变成一次额外的自动重试。
	if retryAt.After(now) && state.backoff.retryAfter.After(retryAt) {
		retryAt = state.backoff.retryAfter
	}
	return Cooldown{
		Until:         state.cooldown,
		Source:        state.backoff.source,
		Streak:        state.backoff.streak,
		Removed:       !state.active,
		ExceedsBudget: !retryAt.Before(c.queueDeadline(ctx, now)),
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
