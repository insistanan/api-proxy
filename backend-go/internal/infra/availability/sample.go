// Package availability 解释真实请求结果，供管理台展示和免费模型排序使用，不执行主动探测。
package availability

import "insistanan/api-proxy/internal/infra/upstreamreq"

const (
	Success     = "success"
	Failure     = "failure"
	Unsupported = "unsupported"
	Credential  = "credential"
	RateLimited = "rate_limited"
	Ignored     = "ignored"
)

// ModelCapacity 仅表示明确的模型满载，可使用上游给出的冷却截止时间。
const ModelCapacity = "model_capacity"

// Sample 不包含正文和明文凭据。CandidateID 是 URL、实际协议和 Key 的组合指纹。
type Sample struct {
	Kind        string `json:"kind"`
	ChannelID   string `json:"channelId"`
	Model       string `json:"model"`
	CandidateID string `json:"candidateId"`
	Outcome     string `json:"outcome"`
	Reason      string `json:"reason"`
	// CooldownUntil 仅记录模型容量错误的显式截止时间；共享冷却读取准入控制器。
	CooldownUntil int64 `json:"cooldownUntil,omitempty"`
}

// Classify 优先使用错误阶段和明确错误码；普通 404/403 不推断模型不支持。
func Classify(success bool, status int, errorType, message string) (string, string) {
	switch errorType {
	case "client_cancelled", "cancelled":
		return Ignored, "client_cancelled"
	case "downstream_write", "local_admission", "queue_full", "queue_timeout", "queue_cooldown", "candidate_removed", "background_busy",
		"channel_branch_capacity", "channel_branch_timeout", "build_request", "request_body", "request_log", "configuration_error",
		"unsupported_protocol", "vision_layer", "image_compress", "local_response", "content_safety", "content_safety_hook",
		"internal_call", "route_validation", "unavailable", "client_error", "local_error", "missing_response", "process_interrupted":
		return Ignored, errorType
	}
	if success {
		return Success, Success
	}
	// 新记录在产生错误时已按完整证据分类，不再从可能被截断的展示文案反推。
	// 兼容仍传入笼统 HTTP 类型的调用方，不能用网关合成的 502 覆盖流中断原因。
	switch errorType {
	case "", "upstream":
		if status >= 300 || upstreamreq.IsUpstreamErrorEnvelope([]byte(message)) {
			errorType = upstreamreq.ResponseErrorType(status, []byte(message))
		}
	}
	switch errorType {
	case "model_unavailable", "model_not_found":
		return Unsupported, errorType
	case "auth", "quota", "credential_or_quota":
		return Credential, errorType
	case "rate_limit", "rate_limited", ModelCapacity:
		return RateLimited, errorType
	case "content_policy", "content_policy_error", "invalid_request_error", "invalid_request", "request_rejected",
		"unsupported_client", "context_length_exceeded", "request_too_large", "upstream_forbidden", "upstream_not_found", "upstream_4xx":
		return Ignored, errorType
	case "", "upstream":
		return Ignored, "unclassified"
	default:
		// 调用方只对实际送出的尝试采样；未正常完成的流即使返回 200 也要计为失败。
		return Failure, errorType
	}
}
