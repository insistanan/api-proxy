package upstreamcontrol

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"
)

var ErrSkipped = errors.New("本请求已放弃此上游组合，跳过重复队列")

type scopeKey struct{}
type candidateKey struct{}

type Scope struct {
	mu       sync.Mutex
	attempts int
	skipped  map[Identity]error
}

type Candidate struct {
	Controller    *Controller
	Identity      Identity
	Compatibility bool
	Ignore429     bool
	// IdentityKind 是本候选实际应用的客户端伪装身份（"claude"/"codex"）；
	// 空值表示不伪装或按协议默认，发送层据此回退协议匹配。
	IdentityKind string
}

func WithScope(ctx context.Context) context.Context {
	if ScopeFromContext(ctx) != nil {
		return ctx
	}
	return context.WithValue(ctx, scopeKey{}, &Scope{skipped: make(map[Identity]error)})
}

func ScopeFromContext(ctx context.Context) *Scope {
	scope, _ := ctx.Value(scopeKey{}).(*Scope)
	return scope
}

func WithCandidate(ctx context.Context, bound Candidate) context.Context {
	return context.WithValue(ctx, candidateKey{}, bound)
}

func CandidateFromContext(ctx context.Context) (Candidate, bool) {
	candidate, ok := ctx.Value(candidateKey{}).(Candidate)
	return candidate, ok
}

func IsLocalError(err error) bool {
	return IsAdmissionError(err) || errors.Is(err, ErrSkipped) || errors.Is(err, ErrBackgroundBusy)
}

func (s *Scope) acquire(ctx context.Context, candidate Candidate) (*Lease, time.Duration, error) {
	s.mu.Lock()
	if cause := s.skipped[candidate.Identity]; cause != nil && (!candidate.Ignore429 || !errors.Is(cause, ErrCooldown)) {
		s.mu.Unlock()
		return nil, 0, fmt.Errorf("%w: %w", ErrSkipped, cause)
	}
	s.mu.Unlock()
	var lease *Lease
	var waited time.Duration
	var err error
	if background, _ := ctx.Value(backgroundKey{}).(bool); background {
		lease, waited, err = candidate.Controller.acquireBackground(ctx, candidate.Identity, candidate.Ignore429)
	} else {
		lease, waited, err = candidate.Controller.acquire(ctx, candidate.Identity, candidate.Ignore429)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if IsAdmissionError(err) {
		s.skipped[candidate.Identity] = err
	}
	if err == nil {
		lease.ignore429 = candidate.Ignore429
		s.attempts++
	}
	return lease, waited, err
}

func AcquireRequest(ctx context.Context) (*Lease, time.Duration, int, error) {
	candidate, bound := CandidateFromContext(ctx)
	if !bound {
		// 非推理的 HTTP 操作不参与 LLM 准入。
		return nil, 0, 0, nil
	}
	if candidate.Controller == nil {
		return nil, 0, 0, fmt.Errorf("上游共享准入控制器未初始化")
	}
	scope := ScopeFromContext(ctx)
	if scope == nil {
		return nil, 0, 0, fmt.Errorf("上游请求未绑定请求级准入状态")
	}
	lease, waited, err := scope.acquire(ctx, candidate)
	scope.mu.Lock()
	attempts := scope.attempts
	scope.mu.Unlock()
	return lease, waited, attempts, err
}
