package proxycore

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"time"

	"insistanan/api-proxy/internal/infra/httpclient"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
)

// FailoverError 封装故障转移错误信息。
type FailoverError struct {
	Status  int
	Body    []byte
	retryAt time.Time
}

func (f *FailoverError) isRateLimit() bool {
	return f != nil && f.Status == http.StatusTooManyRequests
}

// RetryAfter 在最终交付时计算剩余秒数，避免把后续候选耗时重复计入冷却。
func (f *FailoverError) RetryAfter() string {
	if !f.isRateLimit() {
		return ""
	}
	remaining := time.Until(f.retryAt)
	if remaining <= 0 {
		return "0"
	}
	return strconv.FormatInt(int64((remaining-1)/time.Second)+1, 10)
}

// 底层地址和系统错误留在请求日志，客户端只接收可操作的故障类型。
func upstreamNetworkFailure(err error) *FailoverError {
	var networkErr net.Error
	if errors.Is(err, httpclient.ErrStreamIdleTimeout) || (errors.As(err, &networkErr) && networkErr.Timeout()) {
		return &FailoverError{Status: http.StatusGatewayTimeout, Body: []byte("上游响应超时，请稍后重试")}
	}
	return &FailoverError{Status: http.StatusBadGateway, Body: []byte("上游连接失败或响应不完整，请稍后重试")}
}

// mergeFailoverFailure 保留真实候选失败，避免末尾的本地冷却或协议不支持覆盖上游错误。
func mergeFailoverFailure(previous *FailoverError, previousError error, current *FailoverError, currentError error) (*FailoverError, error) {
	if isLocalCooldown(currentError) && previous.isRateLimit() {
		return previous, previousError
	}
	if current != nil && currentError == nil {
		currentError = fmt.Errorf("上游候选返回错误状态 %d", current.Status)
	}
	if types.IsUnsupportedProtocol(currentError) && previousError != nil && !types.IsUnsupportedProtocol(previousError) {
		return previous, previousError
	}
	if current != nil {
		previous = current
	} else if currentError != nil && types.IsUnsupportedProtocol(previousError) && !types.IsUnsupportedProtocol(currentError) {
		previous = nil
	}
	if currentError != nil {
		previousError = currentError
	}
	return previous, previousError
}

// HandleAllChannelsFailed 在没有上游状态时返回渠道不可用（503）。
func HandleAllChannelsFailed(c *ProxyContext, fuzzyMode bool, failure *FailoverError, lastError error, apiType string) {
	if writeFailoverError(c, fuzzyMode, failure, lastError, 503) {
		return
	}
	details := "所有渠道都不可用"
	if lastError != nil {
		details = lastError.Error()
	}
	c.JSON(503, map[string]any{"error": "所有" + apiType + "渠道都不可用", "details": details})
}

// HandleAllKeysFailed 在没有上游状态时保留单渠道的密钥错误（500）。
func HandleAllKeysFailed(c *ProxyContext, fuzzyMode bool, failure *FailoverError, lastError error, apiType string) {
	if writeFailoverError(c, fuzzyMode, failure, lastError, 500) {
		return
	}
	details := "未知错误"
	if lastError != nil {
		details = lastError.Error()
	}
	c.JSON(500, map[string]any{"error": "所有上游" + apiType + "API密钥都不可用", "details": details})
}

// 没有可交付的具体错误时，由调用方补上渠道或密钥的终态说明。
func writeFailoverError(c *ProxyContext, fuzzyMode bool, failure *FailoverError, lastError error, defaultStatus int) bool {
	if types.IsUnsupportedProtocol(lastError) {
		c.JSON(400, map[string]any{"error": map[string]any{"message": lastError.Error(), "type": "unsupported_protocol", "code": "unsupported_protocol"}})
		return true
	}
	if isLocalAdmissionError(lastError) {
		localAdmissionResult(c, lastError, false)
		return true
	}
	if fuzzyMode {
		if failure.isRateLimit() {
			c.Header("Retry-After", failure.RetryAfter())
			c.JSON(http.StatusTooManyRequests, map[string]any{
				"type":  "error",
				"error": map[string]any{"type": "rate_limit_error", "message": "Upstream rate limit reached"},
			})
			return true
		}
		c.JSON(503, map[string]any{
			"type":  "error",
			"error": map[string]any{"type": "service_unavailable", "message": "All upstream channels are currently unavailable"},
		})
		return true
	}
	if failure == nil {
		return false
	}

	status := failure.Status
	if status == 0 {
		status = defaultStatus
	}
	body, err := pipeline.RestoreAttachedResponseBody(c, failure.Body)
	if err != nil {
		c.JSON(500, map[string]any{"error": "敏感信息还原失败", "code": "CONTENT_SAFETY_HOOK_ERROR"})
		return true
	}
	if delay := failure.RetryAfter(); delay != "" {
		c.Header("Retry-After", delay)
	}
	var upstreamError map[string]any
	if err := json.Unmarshal(body, &upstreamError); err != nil {
		c.JSON(status, map[string]any{"error": string(body)})
		return true
	}
	c.JSON(status, upstreamError)
	return true
}
