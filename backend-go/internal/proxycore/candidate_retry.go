package proxycore

import (
	"context"
	"errors"
	"io"
	"maps"
	"math/rand"
	"net"
	"net/url"
	"time"

	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/infra/upstreamreq"
	"insistanan/api-proxy/internal/protocol/types"
)

// candidateRetryState 保存一个 BaseURL 下的失败 Key 和同候选重试次数。
// 每进入一个 BaseURL 都要创建新实例，避免上一轮失败状态影响后续候选。
type candidateRetryState struct {
	failedKeys           map[string]bool
	sameCandidateRetries map[string]int
	maxSameCandidate     int
	maxRetries           int
}

// defaultMaxSameCandidateRetries 同一候选（URL×Key）的最大就地重试次数。
const defaultMaxSameCandidateRetries = 1

// newCandidateRetryState 构造候选重试状态。
func newCandidateRetryState(apiKeyCount int) *candidateRetryState {
	return &candidateRetryState{
		failedKeys:           make(map[string]bool),
		sameCandidateRetries: make(map[string]int),
		maxSameCandidate:     defaultMaxSameCandidateRetries,
		maxRetries:           apiKeyCount * (defaultMaxSameCandidateRetries + 1),
	}
}

// FailedKeys 返回已失败 Key 集合的快照（供 NextAPIKey 排除选取）。
// 每次调用拷贝一份，避免调用方直接修改内部状态。
func (s *candidateRetryState) FailedKeys() map[string]bool {
	return maps.Clone(s.failedKeys)
}

// MaxRetries 返回本候选集的总尝试上限。
func (s *candidateRetryState) MaxRetries() int {
	return s.maxRetries
}

// MarkKeyFailed 标记 Key 失败（本候选集内不再选取）。
func (s *candidateRetryState) MarkKeyFailed(apiKey string) {
	s.failedKeys[apiKey] = true
}

// CanRetryCandidate 判断同候选是否还可就地重试（含 context 取消检查）。
func (s *candidateRetryState) CanRetryCandidate(candidate string, ctx context.Context) bool {
	if s.sameCandidateRetries[candidate] >= s.maxSameCandidate {
		return false
	}
	return ctx != nil && ctx.Err() == nil
}

// RecordCandidateRetry 记录一次同候选重试并返回已重试次数。
func (s *candidateRetryState) RecordCandidateRetry(candidate string) int {
	s.sameCandidateRetries[candidate]++
	return s.sameCandidateRetries[candidate]
}

// RetrySameCandidateError 表示尚未交付时允许使用同一候选的重试预算。
// 空回复、缓冲期缺终态和明确满载分别保留原始原因。
type RetrySameCandidateError struct {
	err error
}

func (e *RetrySameCandidateError) Error() string {
	if e == nil || e.err == nil {
		return "upstream model is temporarily unavailable"
	}
	return e.err.Error()
}

func (e *RetrySameCandidateError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.err
}

// NewRetrySameCandidateError 构造同候选重试错误。
func NewRetrySameCandidateError(err error) error {
	return &RetrySameCandidateError{err: err}
}

// isRetrySameCandidateError 判断错误是否为同候选重试类。
func isRetrySameCandidateError(err error) bool {
	var target *RetrySameCandidateError
	return errors.As(err, &target)
}

// IsUpstreamModelCapacityError 判断上游响应体是否为已知模型容量错误。
// 判据位于 internal/infra/upstreamreq。
func IsUpstreamModelCapacityError(body []byte) bool {
	return upstreamreq.IsUpstreamModelCapacityErrorBody(body)
}

// isClientSideError 仅使用明确的取消或下游交付来源，不从网络错误文本猜测方向。
func isClientSideError(err error) bool {
	switch wrapped := err.(type) {
	case *types.DownstreamWriteError:
		return true
	case interface{ Unwrap() []error }:
		// 上游失败后的通知也可能写失败，附加错误不能覆盖原始故障来源。
		causes := wrapped.Unwrap()
		if len(causes) == 0 {
			return false
		}
		for _, cause := range causes {
			if !isClientSideError(cause) {
				return false
			}
		}
		return true
	case interface{ Unwrap() error }:
		return isClientSideError(wrapped.Unwrap())
	default:
		return errors.Is(err, context.Canceled)
	}
}

// responseCause 剥离上游失败后附加的下游通知写错，保留原始错误链和单独的下游错误。
func responseCause(err error) error {
	if !types.IsDownstreamWriteError(err) || isClientSideError(err) {
		return err
	}
	var joined interface{ Unwrap() []error }
	if !errors.As(err, &joined) {
		return err
	}
	// 多个 %w 可能分别携带协议标记和底层读取错误，不能只取第一个。
	var upstream []error
	for _, cause := range joined.Unwrap() {
		if !isClientSideError(cause) {
			upstream = append(upstream, responseCause(cause))
		}
	}
	return errors.Join(upstream...)
}

// isTransportError 判断错误是否为传输/网络层错误（DNS、TCP 连接拒绝、TLS 握手、超时、EOF 等），
// 排除客户端主动取消和同候选容量重试错误。这类错误归因于网络或 BaseURL 可达性，而非单个 API Key。
func isTransportError(err error) bool {
	if err == nil || localSendFailureKind(err) != "" || isClientSideError(err) || isRetrySameCandidateError(err) {
		return false
	}
	err = responseCause(err)
	if errors.Is(err, httpclient.ErrStreamRead) || errors.Is(err, httpclient.ErrStreamIdleTimeout) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return urlErr.Err != nil && !errors.Is(urlErr.Err, context.Canceled)
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	return false
}

// sleepWithContextJitter 在 base + [0, jitterMax) 的退避期间等待，支持 ctx 取消立即返回。
// 返回 true 表示等待完成，false 表示 ctx 已取消。
func sleepWithContextJitter(ctx context.Context, base, jitterMax time.Duration) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false
	}
	delay := base
	if jitterMax > 0 {
		delay += time.Duration(rand.Int63n(int64(jitterMax)))
	}
	if delay <= 0 {
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
