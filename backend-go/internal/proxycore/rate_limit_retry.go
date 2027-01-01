package proxycore

import (
	"context"
	"time"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/urlhealth"
)

// 限流轮次只属于当前入站请求。源渠道决定由谁重新选路，实际目标决定哪些请求能重发。
type rateLimitTarget struct {
	sourceIndex int
	channelID   string
	model       string
	baseURL     string
}

// 每个 Key 保留已用的普通重试次数，避免交替返回 429 和空响应时重置额度。
type rateLimitRound map[rateLimitTarget]map[string]int

type rateLimitRetries struct {
	base        context.Context
	sourceIndex int
	current     rateLimitRound
	next        rateLimitRound
}

func (c *ProxyContext) startRateLimitRounds() {
	c.State.rateLimits = &rateLimitRetries{base: upstreamcontrol.WithScope(c.Request.Context())}
	c.Request = c.Request.WithContext(c.State.rateLimits.base)
}

func (a UpstreamAttempt) rateLimitTarget(url string) rateLimitTarget {
	return rateLimitTarget{
		sourceIndex: a.Context.State.rateLimits.sourceIndex,
		channelID:   a.Upstream.ID,
		model:       config.ResolveUpstreamModel(a.RequestedModel, a.Upstream),
		baseURL:     url,
	}
}

func (r *rateLimitRetries) schedule(target rateLimitTarget, key string, used int) {
	if r.next == nil {
		r.next = make(rateLimitRound)
	}
	if r.next[target] == nil {
		r.next[target] = make(map[string]int)
	}
	r.next[target][key] = used
}

// 只在本轮所有允许的候选都失败后等待。保留共享准入预算，不累积每次发送的日志上下文。
func (r *rateLimitRetries) advance(c *ProxyContext) bool {
	if len(r.next) == 0 || c.Writer.Written() || !sleepWithContextJitter(c.Request.Context(), 500*time.Millisecond, 250*time.Millisecond) {
		return false
	}
	r.current, r.next = r.next, nil
	c.Request = c.Request.WithContext(r.base)
	return true
}

func (a UpstreamAttempt) runModelRounds() UpstreamAttemptResult {
	c := a.Context
	if c.State.rateLimits != nil {
		// 多渠道由选渠循环推进轮次，不能在第一个渠道耗尽前一直等待。
		return a.tryWithModelMappingFailover()
	}
	c.startRateLimitRounds()
	defer func() { c.State.rateLimits = nil }()
	for {
		result := a.tryWithModelMappingFailover()
		if result.Handled || result.AbortFailover || !c.State.rateLimits.advance(c) {
			if err := c.Request.Context().Err(); err != nil && !result.Handled {
				return handledNeutral(err)
			}
			return result
		}
	}
}

func (a UpstreamAttempt) retryURLs(round rateLimitRound) []urlhealth.Candidate {
	if !a.Upstream.Ignore429 {
		return nil
	}
	var urls []urlhealth.Candidate
	for _, candidate := range a.URLResults {
		if len(round[a.rateLimitTarget(candidate.URL)]) > 0 {
			urls = append(urls, candidate)
		}
	}
	return urls
}

func (s *candidateRetryState) restrictToRateLimited(up *config.UpstreamConfig, url string, allowed map[string]int) {
	for _, key := range up.GetEnabledAPIKeys() {
		if used, ok := allowed[key]; ok {
			s.sameCandidateRetries[url+"\x00"+key] = used
		} else {
			s.MarkKeyFailed(key)
		}
	}
}
