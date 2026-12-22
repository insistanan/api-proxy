package upstreamreq

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"insistanan/api-proxy/internal/protocol/codec"
)

// ResponseErrorKind 表示上游明确声明的业务拒绝原因，供观测与地址健康共用。
type ResponseErrorKind uint8

const (
	ErrorUnknown ResponseErrorKind = iota
	ErrorModelUnsupported
	ErrorCredential
	ErrorRequestRejected
	ErrorRateLimited
)

type responseErrorDetail struct {
	Code   json.RawMessage `json:"code"`
	Type   string          `json:"type"`
	Status string          `json:"status"`
	Param  string          `json:"param"`
}

// ClassifyResponseError 只识别明确错误码；非 JSON 或未知错误仍交给调用方按 HTTP 状态处理。
func ClassifyResponseError(body []byte) ResponseErrorKind {
	return parseResponseError(body).kind
}

type responseErrorInfo struct {
	kind      ResponseErrorKind // 换 Key 和 429 决策只看原有信封层级。
	innerKind ResponseErrorKind // 协议转换包入的原始拒绝同样不能归咎于地址。
	reason    string
}

func (e responseErrorInfo) allowsCapacityMessage() bool {
	return (e.kind == ErrorUnknown || e.kind == ErrorRateLimited) &&
		(e.reason == "" || e.reason == "rate_limit" || e.reason == "upstream_overloaded")
}

func parseResponseError(body []byte) responseErrorInfo {
	var envelope struct {
		responseErrorDetail
		Error    responseErrorDetail `json:"error"`
		Response struct {
			Error struct {
				responseErrorDetail
				// Chat / Claude 转 Responses 时，response.error 内还保留原始信封。
				Inner json.RawMessage `json:"error"`
			} `json:"error"`
		} `json:"response"`
	}
	var info responseErrorInfo
	if len(body) == 0 || json.Unmarshal(body, &envelope) != nil {
		return info
	}
	if inner := envelope.Response.Error.Inner; len(inner) > 0 {
		var detail responseErrorDetail
		if json.Unmarshal(inner, &detail) == nil {
			info.innerKind, info.reason = detail.classify()
		}
	}
	for _, detail := range [...]responseErrorDetail{envelope.Error, envelope.Response.Error.responseErrorDetail, envelope.responseErrorDetail} {
		kind, label := detail.classify()
		if info.reason == "" {
			info.reason = label
		}
		if kind != ErrorUnknown {
			info.kind = kind
			break
		}
	}
	return info
}

func (detail responseErrorDetail) classify() (ResponseErrorKind, string) {
	var code, reason string
	if len(detail.Code) > 0 && detail.Code[0] == '"' {
		if err := json.Unmarshal(detail.Code, &code); err != nil {
			return ErrorUnknown, ""
		}
	}
	for _, value := range [...]string{code, detail.Type, detail.Status} {
		if value == "" {
			continue
		}
		kind, label := classifyCode(strings.ToLower(value), detail.Param)
		if kind != ErrorUnknown {
			return kind, label
		}
		if reason == "" {
			reason = label
		}
	}
	return ErrorUnknown, reason
}

func classifyCode(code, param string) (ResponseErrorKind, string) {
	switch code {
	case "model_not_found", "model_not_supported", "unsupported_model", "model_not_exist":
		if param == "" || param == "model" {
			return ErrorModelUnsupported, "model_unavailable"
		}
		return ErrorRequestRejected, "invalid_request_error"
	case "invalid_api_key", "authentication_error", "invalid_key", "account_deactivated", "unauthenticated":
		return ErrorCredential, "auth"
	case "insufficient_quota", "quota_exceeded", "insufficient_balance", "insufficient_credits", "insufficient_funds", "billing_hard_limit_reached":
		return ErrorCredential, "quota"
	case "context_length_exceeded":
		return ErrorRequestRejected, "context_length_exceeded"
	case "safety_violation":
		return ErrorRequestRejected, "content_policy"
	case "unsupported_client", "client_not_supported":
		return ErrorRequestRejected, "unsupported_client"
	case "rate_limit_exceeded", "rate_limit_error", "resource_exhausted":
		return ErrorRateLimited, "rate_limit"
	case "permission_denied", "permission_error":
		return ErrorUnknown, "upstream_forbidden"
	case "overloaded_error", "server_overloaded":
		return ErrorUnknown, "upstream_overloaded"
	case "do_request_failed":
		return ErrorUnknown, "upstream_request_failed"
	}
	if IsContentPolicyErrorCode(code) {
		return ErrorRequestRejected, "content_policy"
	}
	if IsNonRetryableUpstreamErrorCode(code) {
		return ErrorRequestRejected, "invalid_request_error"
	}
	return ErrorUnknown, ""
}

func (e responseErrorInfo) isRejection() bool {
	return e.kind != ErrorUnknown || e.innerKind != ErrorUnknown || e.reason == "upstream_forbidden"
}

func isRejection(body []byte) bool {
	info := parseResponseError(body)
	return info.isRejection() || info.allowsCapacityMessage() && IsUpstreamModelCapacityMessage(string(body))
}

// IsResponseRejection 只提取交付错误链中的业务拒绝，不能凭网关合成的 502 将其记为地址故障。
func IsResponseRejection(err error) bool {
	var envelope *codec.ResponseEnvelopeError
	if errors.As(err, &envelope) {
		return isRejection(envelope.Payload)
	}
	var event *codec.StreamEventError
	return errors.As(err, &event) && isRejection([]byte(event.Payload))
}

// IsEndpointFailure 判断完整 HTTP 错误响应是否说明地址故障，与是否换 Key 重试分开。
// 凭据、配额、模型和请求拒绝不影响同地址下其他 Key；网络及读体错误由调用方另行记录。
func IsEndpointFailure(statusCode int, body []byte) bool {
	if statusCode >= http.StatusOK && statusCode < http.StatusMultipleChoices && !IsUpstreamErrorEnvelope(body) {
		return false
	}
	return ClassifyResponseFailure(statusCode, body).EndpointFailure
}
