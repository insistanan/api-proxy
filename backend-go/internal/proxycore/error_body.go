package proxycore

import (
	"net/http"

	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/types"
)

// ProxyErrorBody 按入口协议生成网关自身的错误响应体。
// 各协议共用 code（稳定的机器可读错误码）与 message（面向调用方的说明），
// 只在信封外层和错误类型名上保留协议差异。
func ProxyErrorBody(kind scheduler.ChannelKind, status int, code, message string) any {
	switch kind {
	case scheduler.ChannelKindMessages:
		detail := map[string]any{"type": anthropicErrorType(status), "message": message}
		if code != "" {
			detail["code"] = code
		}
		return map[string]any{"type": "error", "error": detail}
	case scheduler.ChannelKindGemini:
		return types.GeminiError{Error: types.GeminiErrorDetail{
			Code: status, Message: message, Status: geminiErrorStatus(status),
		}}
	default:
		detail := map[string]any{"type": openAIErrorType(status), "message": message}
		if code != "" {
			detail["code"] = code
		}
		return map[string]any{"error": detail}
	}
}

// WriteError 以当前请求入口协议的错误信封写出网关错误；上游原始错误体应透传而不是改写。
func (c *ProxyContext) WriteError(status int, code, message string) {
	c.JSON(status, ProxyErrorBody(c.State.Kind, status, code, message))
}

func anthropicErrorType(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case 529:
		return "overloaded_error"
	}
	if status >= http.StatusInternalServerError {
		return "api_error"
	}
	return "invalid_request_error"
}

func openAIErrorType(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	}
	if status >= http.StatusInternalServerError {
		return "server_error"
	}
	return "invalid_request_error"
}

func geminiErrorStatus(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "ABORTED"
	case http.StatusTooManyRequests:
		return "RESOURCE_EXHAUSTED"
	case http.StatusInternalServerError:
		return "INTERNAL"
	case http.StatusServiceUnavailable, http.StatusBadGateway:
		return "UNAVAILABLE"
	case http.StatusGatewayTimeout:
		return "DEADLINE_EXCEEDED"
	}
	return "UNKNOWN"
}
