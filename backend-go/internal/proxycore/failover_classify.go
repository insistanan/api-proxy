package proxycore

import (
	"encoding/json"
	"strings"

	"insistanan/api-proxy/internal/infra/upstreamreq"
)

// ShouldRetryWithNextKey 判断是否应该使用下一个密钥重试
// 返回: (shouldFailover bool, isQuotaRelated bool)
//
// 保留协议参数以兼容调用方。分类不记录上游正文，最终决策由请求处理层记录。
func ShouldRetryWithNextKey(statusCode int, bodyBytes []byte, fuzzyMode bool, _ string) (bool, bool) {
	if fuzzyMode {
		return shouldRetryWithNextKeyFuzzy(statusCode, bodyBytes)
	}
	return shouldRetryWithNextKeyNormal(statusCode, bodyBytes)
}

// Fuzzy 模式排除请求尺寸和不可重试错误后，对其余非 2xx 响应允许 failover。
func shouldRetryWithNextKeyFuzzy(statusCode int, bodyBytes []byte) (bool, bool) {
	if statusCode >= 200 && statusCode < 300 {
		return false, false
	}
	if statusCode == 411 || statusCode == 413 || statusCode == 414 || statusCode == 431 {
		return false, false
	}
	if len(bodyBytes) > 0 && upstreamreq.IsNonRetryableUpstreamErrorBody(bodyBytes) {
		return false, false
	}
	if statusCode == 402 || statusCode == 429 {
		return true, true
	}
	if len(bodyBytes) > 0 {
		_, quota := classifyByErrorMessage(bodyBytes)
		return true, quota
	}
	return true, false
}

func shouldRetryWithNextKeyNormal(statusCode int, bodyBytes []byte) (bool, bool) {
	if len(bodyBytes) > 0 && upstreamreq.IsNonRetryableUpstreamErrorBody(bodyBytes) {
		return false, false
	}
	failover, quota := upstreamreq.ClassifyUpstreamStatus(statusCode)
	if failover && quota {
		return true, true
	}
	// 即使状态码已触发切换，正文仍可能表明需要降低 Key 优先级。
	msgFailover, msgQuota := classifyByErrorMessage(bodyBytes)
	return failover || msgFailover, msgQuota
}

func classifyByErrorMessage(bodyBytes []byte) (bool, bool) {
	var errResp map[string]interface{}
	if err := json.Unmarshal(bodyBytes, &errResp); err != nil {
		return false, false
	}
	errObj, ok := errResp["error"].(map[string]interface{})
	if !ok {
		return false, false
	}
	if code, ok := errObj["code"].(string); ok && upstreamreq.IsNonRetryableUpstreamErrorCode(code) {
		return false, false
	}

	for _, field := range []string{"message", "upstream_error", "detail"} {
		if msg, ok := errObj[field].(string); ok {
			if failover, quota := classifyMessage(msg); failover {
				return true, quota
			}
		}
	}
	if upstreamErr, ok := errObj["upstream_error"].(map[string]interface{}); ok {
		if msg, ok := upstreamErr["message"].(string); ok {
			if failover, quota := classifyMessage(msg); failover {
				return true, quota
			}
		}
	}
	if errType, ok := errObj["type"].(string); ok {
		return classifyErrorType(errType)
	}
	return false, false
}

func classifyMessage(msg string) (bool, bool) {
	text := strings.ToLower(msg)
	if containsKeyword(text,
		"insufficient", "quota", "credit", "balance",
		"rate limit", "limit exceeded", "exceeded",
		"billing", "payment", "subscription",
		"积分不足", "余额不足", "请求数限制", "额度", "预扣费",
	) {
		return true, true
	}
	return containsKeyword(text,
		"invalid", "unauthorized", "authentication",
		"api key", "apikey", "token", "expired",
		"permission", "forbidden", "denied",
		"密钥无效", "认证失败", "权限不足",
	) || upstreamreq.IsUpstreamModelCapacityMessage(msg) || containsKeyword(text,
		"timeout", "timed out", "temporarily",
		"overloaded", "unavailable", "retry",
		"server error", "internal error",
		"超时", "暂时", "重试",
	), false
}

func classifyErrorType(errType string) (bool, bool) {
	text := strings.ToLower(errType)
	if containsKeyword(text,
		"over_quota", "quota_exceeded", "rate_limit",
		"billing", "insufficient", "payment",
	) {
		return true, true
	}
	return containsKeyword(text,
		"authentication", "authorization", "permission",
		"invalid_api_key", "invalid_token", "expired",
		"server_error", "internal_error", "service_unavailable",
		"timeout", "overloaded",
	), false
}

func containsKeyword(text string, keywords ...string) bool {
	for _, keyword := range keywords {
		if strings.Contains(text, keyword) {
			return true
		}
	}
	return false
}
