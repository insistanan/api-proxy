package proxycore

import (
	"errors"
	"insistanan/api-proxy/internal/infra/upstreamcontrol"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"net/http"
)

func isLocalAdmissionError(err error) bool {
	return upstreamcontrol.IsLocalError(err) || errors.Is(err, scheduler.ErrBranchCapacity)
}

// 本地容量不足只排除当前 URL 的 Key，不更新持久化失败或渠道健康指标。
func skipLocalAdmissionCandidate(err error, state *upstreamFailoverState, retryState *candidateRetryState, apiKey string) bool {
	if !upstreamcontrol.IsLocalError(err) {
		return false
	}
	state.lastError = err
	state.markNeutralTermination()
	retryState.MarkKeyFailed(apiKey)
	return true
}

func localAdmissionResult(c *ProxyContext, err error, allowFailover bool) UpstreamAttemptResult {
	result := newUpstreamAttemptResult(false, "", 0, nil, nil, err).withHealth(channelHealthNeutral)
	if !allowFailover {
		code := "local_capacity_error"
		if errors.Is(err, scheduler.ErrBranchCapacity) {
			code = "channel_branch_capacity_exceeded"
		}
		c.JSON(http.StatusServiceUnavailable, map[string]any{"error": map[string]any{"type": "local_capacity_error", "code": code, "message": err.Error()}})
		result.Handled = true
	}
	return result
}
