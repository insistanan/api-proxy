// 故障转移分类：重试判定、内容审核兼容与同候选兼容能力探测。

package proxycore

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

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

// IsPromptCacheKeyUnsupported 判断上游是否明确拒绝 prompt_cache_key。
// 只接受 4xx 的“参数不支持”语义，避免将“该字段必填”等不同错误误判为可删除字段。
func IsPromptCacheKeyUnsupported(statusCode int, bodyBytes []byte) bool {
	if statusCode < 400 || statusCode >= 500 || len(bodyBytes) == 0 {
		return false
	}

	message := string(bodyBytes)
	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Param   string `json:"param"`
		} `json:"error"`
	}
	if json.Unmarshal(bodyBytes, &envelope) == nil {
		if envelope.Error.Message != "" {
			message = envelope.Error.Message
		}
		if strings.EqualFold(strings.TrimSpace(envelope.Error.Param), "prompt_cache_key") {
			message += " prompt_cache_key"
		}
	}

	normalized := strings.ToLower(message)
	if !strings.Contains(normalized, "prompt_cache_key") {
		return false
	}
	unsupportedMarkers := []string{
		"unsupported parameter",
		"unsupported field",
		"unknown parameter",
		"unknown field",
		"unrecognized parameter",
		"not supported",
		"does not support",
		"不支持",
	}
	for _, marker := range unsupportedMarkers {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return false
}

// IsReasoningContentRequired 判断上游是否因 thinking 历史缺少 reasoning_content
// 拒绝了请求。仅识别明确的 4xx 字段校验，避免把普通推理模型错误误判为兼容能力。
func IsReasoningContentRequired(statusCode int, bodyBytes []byte) bool {
	if statusCode < 400 || statusCode >= 500 || len(bodyBytes) == 0 {
		return false
	}

	message := strings.ToLower(string(bodyBytes))
	if !strings.Contains(message, "reasoning_content") {
		return false
	}
	return strings.Contains(message, "thinking mode") &&
		(strings.Contains(message, "must be passed back") || strings.Contains(message, "passed back to the api"))
}

func shouldFailoverToNextChannel(bodyBytes []byte, activeChannelCount int) bool {
	return activeChannelCount > 1 && upstreamreq.IsContentPolicyErrorBody(bodyBytes)
}

// buildContentPolicyCompatibilityBody 保持 JSON 解码结果不变，将容易被原始字节扫描
// 误判的非 ASCII 文本和审核错误码改为 JSON Unicode 转义。
func buildContentPolicyCompatibilityBody(bodyBytes []byte) ([]byte, bool, error) {
	if !json.Valid(bodyBytes) {
		return nil, false, fmt.Errorf("内容审核兼容重试的请求体不是有效 JSON")
	}

	replacements := []struct {
		plain   []byte
		escaped []byte
	}{
		{[]byte("sensitive_words_detected"), []byte(`sensitive\u005fwords_detected`)},
		{[]byte("content_policy_violation"), []byte(`content\u005fpolicy_violation`)},
		{[]byte("content_filter"), []byte(`content\u005ffilter`)},
		{[]byte("content_blocked"), []byte(`content\u005fblocked`)},
		{[]byte("moderation_blocked"), []byte(`moderation\u005fblocked`)},
	}

	result := append([]byte(nil), bodyBytes...)
	changed := false
	for _, replacement := range replacements {
		if bytes.Contains(result, replacement.plain) {
			result = bytes.ReplaceAll(result, replacement.plain, replacement.escaped)
			changed = true
		}
	}

	result, unicodeChanged, err := escapeNonASCIIInJSONStrings(result)
	if err != nil {
		return nil, false, err
	}
	return result, changed || unicodeChanged, nil
}

func escapeNonASCIIInJSONStrings(bodyBytes []byte) ([]byte, bool, error) {
	result := make([]byte, 0, len(bodyBytes))
	inString := false
	escaped := false
	changed := false

	for i := 0; i < len(bodyBytes); {
		b := bodyBytes[i]
		if !inString {
			result = append(result, b)
			if b == '"' {
				inString = true
			}
			i++
			continue
		}

		if escaped {
			result = append(result, b)
			escaped = false
			i++
			continue
		}
		if b == '\\' {
			result = append(result, b)
			escaped = true
			i++
			continue
		}
		if b == '"' {
			result = append(result, b)
			inString = false
			i++
			continue
		}
		if b < utf8.RuneSelf {
			result = append(result, b)
			i++
			continue
		}

		r, size := utf8.DecodeRune(bodyBytes[i:])
		if r == utf8.RuneError && size == 1 {
			return nil, false, fmt.Errorf("内容审核兼容重试的请求体包含无效 UTF-8")
		}
		if r <= 0xffff {
			result = appendJSONUnicodeEscape(result, uint16(r))
		} else {
			high, low := utf16.EncodeRune(r)
			result = appendJSONUnicodeEscape(result, uint16(high))
			result = appendJSONUnicodeEscape(result, uint16(low))
		}
		changed = true
		i += size
	}

	return result, changed, nil
}

func appendJSONUnicodeEscape(dst []byte, value uint16) []byte {
	const hex = "0123456789abcdef"
	return append(dst,
		'\\', 'u',
		hex[value>>12],
		hex[(value>>8)&0xf],
		hex[(value>>4)&0xf],
		hex[value&0xf],
	)
}
