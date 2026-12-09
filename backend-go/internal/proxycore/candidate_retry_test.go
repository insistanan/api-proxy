package proxycore

import (
	"context"
	"errors"
	"testing"
)

func TestCandidateRetryStateLifecycle(t *testing.T) {
	ctx := context.Background()
	s := newCandidateRetryState(2)

	if s.MaxRetries() != 4 { // 2 keys × (1 same-candidate retry + 1)
		t.Fatalf("MaxRetries = %d, want 4", s.MaxRetries())
	}

	candidate := "https://a.example.com\x00key-1"
	if !s.CanRetryCandidate(candidate, ctx) {
		t.Fatal("首次应可重试")
	}
	if got := s.RecordCandidateRetry(candidate); got != 1 {
		t.Fatalf("重试计数 = %d, want 1", got)
	}
	if s.CanRetryCandidate(candidate, ctx) {
		t.Fatal("超过同候选重试上限后不应再重试")
	}

	s.MarkKeyFailed("key-1")
	// 已取消的 context 不允许重试。
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if s.CanRetryCandidate("other", canceled) {
		t.Fatal("context 已取消不应重试")
	}
}

func TestRetrySameCandidateErrorChain(t *testing.T) {
	inner := errors.New("inner")
	err := NewRetrySameCandidateError(inner)
	if !isRetrySameCandidateError(err) {
		t.Fatal("应识别为同候选重试错误")
	}
	if !errors.Is(err, inner) {
		t.Fatal("应保留错误链")
	}
	if !isRetrySameCandidateError(errors.Join(errors.New("other"), err)) {
		t.Fatal("合并错误中也应识别同候选重试错误")
	}
	if isRetrySameCandidateError(errors.New("plain")) {
		t.Fatal("普通错误不得误判")
	}
}
