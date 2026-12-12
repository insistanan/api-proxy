package proxycore

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/types"
)

func TestCandidateRetryStateLifecycle(t *testing.T) {
	ctx := context.Background()
	s := newCandidateRetryState(2)

	if s.MaxRetries() != 4 { // 2 keys × (1 same-candidate retry + 1)
		t.Fatalf("MaxRetries = %d, want 4", s.MaxRetries())
	}

	candidate := "https://a.example.com\x00key-1"
	require.True(t, s.CanRetryCandidate(candidate, ctx), "首次应可重试")
	if got := s.RecordCandidateRetry(candidate); got != 1 {
		t.Fatalf("重试计数 = %d, want 1", got)
	}
	require.False(t, s.CanRetryCandidate(candidate, ctx), "超过同候选重试上限后不应再重试")

	s.MarkKeyFailed("key-1")
	// 已取消的 context 不允许重试。
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.False(t, s.CanRetryCandidate("other", canceled), "context 已取消不应重试")
}

func TestRetrySameCandidateErrorChain(t *testing.T) {
	inner := errors.New("inner")
	err := NewRetrySameCandidateError(inner)
	require.True(t, isRetrySameCandidateError(err), "应识别为同候选重试错误")
	require.True(t, errors.Is(err, inner), "应保留错误链")
	require.True(t, isRetrySameCandidateError(errors.Join(errors.New("other"), err)), "合并错误中也应识别同候选重试错误")
	require.False(t, isRetrySameCandidateError(errors.New("plain")), "普通错误不得误判")
}

func TestIsTransportError(t *testing.T) {
	notification := &types.DownstreamWriteError{Err: &net.OpError{Op: "write", Err: errors.New("disconnected")}}
	require.False(t, isTransportError(errors.Join(errors.New("invalid event"), notification)))
	require.True(t, isTransportError(errors.Join(io.ErrUnexpectedEOF, notification)))
	require.True(t, isTransportError(httpclient.ErrStreamIdleTimeout))
	require.False(t, isTransportError(nil), "nil 不应判定为传输错误")
	require.False(t, isTransportError(context.Canceled), "context.Canceled 属于客户端取消，不应判定为传输错误")
	require.False(t, isTransportError(&url.Error{Op: "Post", URL: "https://example.com", Err: context.Canceled}), "包装 context.Canceled 的 url.Error 不应判定为传输错误")
	require.False(t, isTransportError(NewRetrySameCandidateError(&net.OpError{Op: "dial", Err: errors.New("refused")})), "同候选重试错误不应判定为传输错误")
	require.True(t, isTransportError(&net.DNSError{Err: "no such host", Name: "api.example.com"}), "DNSError 应判定为传输错误")
	require.False(t, !isTransportError(&url.Error{Op: "Post", URL: "https://example.com", Err: errors.New("connection refused")}), "非取消的 url.Error 应判定为传输错误")
	require.False(t, !isTransportError(io.EOF) || !isTransportError(io.ErrUnexpectedEOF), "EOF / ErrUnexpectedEOF 应判定为传输错误")
	require.False(t, isTransportError(errors.New("plain error")), "普通错误不应判定为传输错误")
}

func TestSleepWithContextJitter(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.False(t, sleepWithContextJitter(ctx, 50*time.Millisecond, 50*time.Millisecond), "已取消的 context 应立即返回 false")

	require.True(t, sleepWithContextJitter(context.Background(), 1*time.Millisecond, 2*time.Millisecond), "正常等待完成应返回 true")
}
