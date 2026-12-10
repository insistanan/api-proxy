package proxycore

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"testing"
	"time"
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

func TestIsTransportError(t *testing.T) {
	if isTransportError(nil) {
		t.Fatal("nil 不应判定为传输错误")
	}
	if isTransportError(context.Canceled) {
		t.Fatal("context.Canceled 属于客户端取消，不应判定为传输错误")
	}
	if isTransportError(&url.Error{Op: "Post", URL: "https://example.com", Err: context.Canceled}) {
		t.Fatal("包装 context.Canceled 的 url.Error 不应判定为传输错误")
	}
	if isTransportError(NewRetrySameCandidateError(&net.OpError{Op: "dial", Err: errors.New("refused")})) {
		t.Fatal("同候选重试错误不应判定为传输错误")
	}
	if !isTransportError(&net.DNSError{Err: "no such host", Name: "api.example.com"}) {
		t.Fatal("DNSError 应判定为传输错误")
	}
	if !isTransportError(&url.Error{Op: "Post", URL: "https://example.com", Err: errors.New("connection refused")}) {
		t.Fatal("非取消的 url.Error 应判定为传输错误")
	}
	if !isTransportError(io.EOF) || !isTransportError(io.ErrUnexpectedEOF) {
		t.Fatal("EOF / ErrUnexpectedEOF 应判定为传输错误")
	}
	if isTransportError(errors.New("plain error")) {
		t.Fatal("普通错误不应判定为传输错误")
	}
}

func TestSleepWithContextJitter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sleepWithContextJitter(ctx, 50*time.Millisecond, 50*time.Millisecond) {
		t.Fatal("已取消的 context 应立即返回 false")
	}

	if !sleepWithContextJitter(context.Background(), 1*time.Millisecond, 2*time.Millisecond) {
		t.Fatal("正常等待完成应返回 true")
	}
}
