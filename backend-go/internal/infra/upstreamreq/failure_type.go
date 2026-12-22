package upstreamreq

import "net/http"

// ResponseFailure 分开保留调度判据、日志原因和地址健康证据，不从展示用的原因反推重试许可。
type ResponseFailure struct {
	Kind            ResponseErrorKind
	Reason          string
	ModelCapacity   bool
	EndpointFailure bool
}

// ResponseErrorType 返回有限的日志分类，不把任意上游字符串当作统计维度。
func ResponseErrorType(status int, body []byte) string {
	return ClassifyResponseFailure(status, body).Reason
}

// ClassifyResponseFailure 只用于已确认的失败。状态为 0 表示流内错误事件，2xx 表示已识别的错误信封。
func ClassifyResponseFailure(status int, body []byte) ResponseFailure {
	detail := parseResponseError(body)
	failure := ResponseFailure{Kind: detail.kind, Reason: detail.reason}
	failure.ModelCapacity = detail.allowsCapacityMessage() && IsUpstreamModelCapacityMessage(string(body))
	if failure.ModelCapacity {
		failure.Reason = "model_capacity"
	} else if failure.Reason == "" {
		failure.Reason = httpFailureType(status)
	}
	if !detail.isRejection() && !failure.ModelCapacity {
		failure.EndpointFailure = status == http.StatusRequestTimeout ||
			status >= http.StatusInternalServerError && status < 600 ||
			status >= http.StatusOK && status < http.StatusMultipleChoices
	}
	return failure
}

func httpFailureType(status int) string {
	switch status {
	case 0:
		return "stream_error"
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "auth"
	case http.StatusPaymentRequired:
		return "quota"
	case http.StatusForbidden:
		return "upstream_forbidden"
	case http.StatusNotFound:
		return "upstream_not_found"
	case http.StatusRequestTimeout:
		return "upstream_request_timeout"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit"
	case http.StatusInternalServerError:
		return "upstream_internal_error"
	case http.StatusBadGateway:
		return "upstream_bad_gateway"
	case http.StatusServiceUnavailable:
		return "upstream_unavailable"
	case http.StatusGatewayTimeout:
		return "upstream_gateway_timeout"
	}
	switch {
	case status >= 500:
		return "upstream_5xx"
	case status >= 400:
		return "upstream_4xx"
	case status >= 300:
		return "upstream_redirect"
	case status >= 200:
		return "error_envelope"
	default:
		return "upstream"
	}
}
