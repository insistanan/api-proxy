package upstreamcontrol

import (
	"fmt"
	"time"
)

// State 不含地址或凭据，可安全用于管理台与本地准入错误。
type State struct {
	Running       int    `json:"running"`
	Limit         int    `json:"limit"`
	Queued        int    `json:"queued"`
	CooldownUntil int64  `json:"cooldownUntil,omitempty"`
	CooldownID    string `json:"cooldownId,omitempty"`
}

func entryState(state *entry, now time.Time) State {
	result := State{Running: state.running, Limit: state.limit, Queued: len(state.queue)}
	if state.cooldown.After(now) {
		result.CooldownUntil = state.cooldown.UnixMilli()
	}
	return result
}

func (c *Controller) State(id Identity) (State, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.entries[id]
	if state == nil || !state.active {
		return State{}, false
	}
	now := time.Now()
	result := entryState(state, now)
	if state.canSkipCooldown(now) {
		result.CooldownID = state.backoff.cooldownID
	}
	return result, true
}

type AdmissionError struct {
	Cause  error
	State  State
	Waited time.Duration
}

func (e *AdmissionError) Unwrap() error { return e.Cause }
func (e *AdmissionError) Error() string {
	detail := fmt.Sprintf("%v（共享请求 %d/%d，排队 %d，已等待 %dms", e.Cause, e.State.Running, e.State.Limit, e.State.Queued, e.Waited.Milliseconds())
	if e.State.CooldownUntil > 0 {
		detail += fmt.Sprintf("，冷却至 %s", time.UnixMilli(e.State.CooldownUntil).Format(time.RFC3339))
	}
	return detail + "）"
}

func admissionError(cause error, state *entry, started time.Time) error {
	now := time.Now()
	return &AdmissionError{Cause: cause, State: entryState(state, now), Waited: now.Sub(started)}
}
