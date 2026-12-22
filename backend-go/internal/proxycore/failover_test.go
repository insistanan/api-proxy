package proxycore

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type expectedRetry uint8

const (
	noRetry expectedRetry = iota
	nextKey
	nextQuotaKey
)

func checkRetry(t *testing.T, want expectedRetry, failover, quota bool) {
	t.Helper()
	assert.Falsef(t, failover != (want != noRetry) || quota != (want == nextQuotaKey), "retry = (failover: %v, quota: %v), want (failover: %v, quota: %v)", failover, quota, want != noRetry, want == nextQuotaKey)
}

type classifyCase struct {
	name, input string
	want        expectedRetry
}

func checkClassifier(t *testing.T, classify func(string) (bool, bool), cases []classifyCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			failover, quota := classify(tc.input)
			checkRetry(t, tc.want, failover, quota)
		})
	}
}

func TestClassifyMessage(t *testing.T) {
	checkClassifier(t, classifyMessage, []classifyCase{
		{"insufficient credits", "You have insufficient credits", nextQuotaKey},
		{"quota exceeded", "API quota exceeded for this month", nextQuotaKey},
		{"rate limit", "Rate limit exceeded, please retry later", nextQuotaKey},
		{"balance", "Account balance is zero", nextQuotaKey},
		{"billing", "Billing issue detected", nextQuotaKey},
		{"中文-积分不足", "您的积分不足，请充值", nextQuotaKey},
		{"中文-余额不足", "账户余额不足", nextQuotaKey},
		{"中文-请求数限制", "已达到请求数限制", nextQuotaKey},
		{"invalid api key", "Invalid API key provided", nextKey},
		{"unauthorized", "Unauthorized access", nextKey},
		{"token expired", "Your token has expired", nextKey},
		{"permission denied", "Permission denied for this resource", nextKey},
		{"中文-密钥无效", "密钥无效，请检查", nextKey},
		{"timeout", "Request timeout, please retry", nextKey},
		{"server overloaded", "Server is overloaded", nextKey},
		{"temporarily unavailable", "Service temporarily unavailable", nextKey},
		{"中文-超时", "请求超时", nextKey},
		{"normal error", "Something went wrong", noRetry},
		{"validation error", "Field 'name' is required", noRetry},
		{"empty message", "", noRetry},
	})
}

func TestClassifyErrorType(t *testing.T) {
	for want, names := range map[expectedRetry][]string{
		nextQuotaKey: {"over_quota", "quota_exceeded", "rate_limit_exceeded", "billing_error", "insufficient_funds"},
		nextKey:      {"authentication_error", "invalid_api_key", "permission_denied", "server_error", "internal_error", "service_unavailable"},
		noRetry:      {"invalid_request", "validation_error", "unknown_error"},
	} {
		for _, name := range names {
			t.Run(name, func(t *testing.T) {
				failover, quota := classifyErrorType(name)
				checkRetry(t, want, failover, quota)
			})
		}
	}
}

func TestClassifyByErrorMessage(t *testing.T) {
	checkClassifier(t, func(body string) (bool, bool) {
		return classifyByErrorMessage([]byte(body))
	}, []classifyCase{
		{"quota error in message", `{"error":{"message":"You have exceeded your quota","type":"error"}}`, nextQuotaKey},
		{"auth error in message", `{"error":{"message":"Invalid API key","type":"error"}}`, nextKey},
		{"quota error in type", `{"error":{"message":"Error occurred","type":"over_quota"}}`, nextQuotaKey},
		{"server error in type", `{"error":{"message":"Error occurred","type":"server_error"}}`, nextKey},
		{"no failover keywords", `{"error":{"message":"Bad request format","type":"invalid_request"}}`, noRetry},
		{"empty body", `{}`, noRetry},
		{"no error field", `{"status":"error"}`, noRetry},
		{"upstream_error string field - auth error", `{"error":{"type":"upstream_error","upstream_error":"Invalid API key provided"}}`, nextKey},
		{"upstream_error string field - quota error", `{"error":{"type":"upstream_error","upstream_error":"Rate limit exceeded, please retry later"}}`, nextQuotaKey},
		{"upstream_error nested object with message", `{"error":{"type":"upstream_error","upstream_error":{"message":"Insufficient credits"}}}`, nextQuotaKey},
		{"detail field - auth error", `{"error":{"type":"error","detail":"Token expired, please refresh"}}`, nextKey},
	})
}

func TestClassifyByErrorMessage_InvalidJSON(t *testing.T) {
	for _, body := range [][]byte{[]byte("not json"), []byte("{invalid}"), []byte(""), nil} {
		failover, quota := classifyByErrorMessage(body)
		assert.False(t, failover || quota, "classifyByErrorMessage(%q) should return (false, false) for invalid JSON", body)
	}
}

func TestShouldRetryWithNextKey_403WithPredeductQuotaError(t *testing.T) {
	// 使用生产环境的精确 JSON 格式。
	body := `{"error":{"type":"new_api_error","message":"预扣费额度失败, 用户剩余额度: ¥0.053950, 需要预扣费额度: ¥0.191160, 下次重置时间: 2025-01-01 00:00:00"},"type":"error"}`
	checkRetryResponse(t, 403, body, false, nextQuotaKey)
}

func checkRetryResponse(t *testing.T, status int, body string, fuzzy bool, want expectedRetry) {
	t.Helper()
	var raw []byte
	if body != "" {
		raw = []byte(body)
	}
	failover, quota := ShouldRetryWithNextKey(status, raw, fuzzy, "Messages")
	checkRetry(t, want, failover, quota)
}

func BenchmarkShouldRetryWithNextKey(b *testing.B) {
	body := []byte(`{"error":{"upstream_error":{"message":"Quota exceeded"}}}`)
	for _, tc := range []struct {
		name  string
		fuzzy bool
	}{
		{"normal", false},
		{"fuzzy", true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ShouldRetryWithNextKey(503, body, tc.fuzzy, "Messages")
			}
		})
	}
}

func TestShouldRetryWithNextKey(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   expectedRetry
	}{
		{"403 with chinese quota message", 403, `{"error":{"type":"new_api_error","message":"预扣费额度失败, 用户剩余额度: ¥0.053950"},"type":"error"}`, nextQuotaKey},
		{"401 always failover", 401, "{}", nextKey},
		{"402 always failover with quota", 402, "{}", nextQuotaKey},
		{"408 always failover", 408, "{}", nextKey},
		{"500 always failover", 500, "{}", nextKey},
		{"400 with quota message", 400, `{"error":{"message":"Quota exceeded"}}`, nextQuotaKey},
		{"400 with auth message", 400, `{"error":{"message":"Invalid API key"}}`, nextKey},
		{"400 without failover keywords", 400, `{"error":{"message":"Bad request"}}`, noRetry},
		{"404 never failover", 404, "{}", noRetry},
		{"200 never failover", 200, "{}", noRetry},
	} {
		t.Run(tc.name, func(t *testing.T) { checkRetryResponse(t, tc.status, tc.body, false, tc.want) })
	}
}

func TestShouldRetryWithNextKeyFuzzyMode(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		want   expectedRetry
	}{
		{"200 OK", 200, noRetry},
		{"201 Created", 201, noRetry},
		{"301 Redirect", 301, nextKey},
		{"302 Found", 302, nextKey},
		{"400 Bad Request", 400, nextKey},
		{"401 Unauthorized", 401, nextKey},
		{"402 Payment Required", 402, nextQuotaKey},
		{"403 Forbidden", 403, nextKey},
		{"404 Not Found", 404, nextKey},
		{"422 Unprocessable Entity", 422, nextKey},
		{"429 Too Many Requests", 429, nextQuotaKey},
		// 换 Key 或渠道不会改变请求大小。
		{"411 Length Required", 411, noRetry},
		{"413 Payload Too Large", 413, noRetry},
		{"414 URI Too Long", 414, noRetry},
		{"431 Request Header Fields Too Large", 431, noRetry},
		{"500 Internal Server Error", 500, nextKey},
		{"502 Bad Gateway", 502, nextKey},
		{"503 Service Unavailable", 503, nextKey},
	} {
		t.Run(tc.name, func(t *testing.T) { checkRetryResponse(t, tc.status, "", true, tc.want) })
	}
}

func TestShouldRetryWithNextKey_SensitiveWordsDetected(t *testing.T) {
	body := `{"error":{"message":"sensitive words detected","type":"new_api_error","param":"","code":"sensitive_words_detected"}}`
	for _, tc := range []struct {
		name   string
		status int
		fuzzy  bool
	}{
		{"500 normal mode", 500, false},
		{"500 fuzzy mode", 500, true},
		{"400 normal mode", 400, false},
	} {
		t.Run(tc.name, func(t *testing.T) { checkRetryResponse(t, tc.status, body, tc.fuzzy, noRetry) })
	}
}

func TestShouldFailoverToNextChannel_ContentPolicyOnly(t *testing.T) {
	contentPolicyBody := []byte(`{"error":{"code":"sensitive_words_detected"}}`)
	invalidRequestBody := []byte(`{"error":{"code":"invalid_request"}}`)

	require.True(t, shouldFailoverToNextChannel(contentPolicyBody, 2), "存在其他渠道时，内容审核错误应跳过当前渠道")
	require.False(t, shouldFailoverToNextChannel(contentPolicyBody, 1), "只有一个渠道时，不应伪造渠道 failover")
	require.False(t, shouldFailoverToNextChannel(invalidRequestBody, 2), "普通无效请求不应切换渠道")
}

func TestBuildContentPolicyCompatibilityBodyPreservesJSONValue(t *testing.T) {
	body := []byte(`{"input":[{"type":"input_text","text":"工资发放与交通补助"},{"type":"function_call_output","output":"{\"error\":{\"code\":\"sensitive_words_detected\"}}"}],"note":"content_policy_violation"}`)
	escaped, changed, err := buildContentPolicyCompatibilityBody(body)
	require.NoError(t, err, "构建兼容请求失败: %v", err)
	require.True(t, changed, "包含非 ASCII 文本或审核错误码时应生成转义请求")
	require.False(t, bytes.Contains(escaped, []byte("sensitive_words_detected")) || bytes.Contains(escaped, []byte("content_policy_violation")), "转义请求仍包含连续审核错误码: %s", escaped)
	require.False(t, bytes.Contains(escaped, []byte("工资发放")) || bytes.Contains(escaped, []byte("交通补助")), "转义请求仍包含原始非 ASCII 文本: %s", escaped)

	var originalValue interface{}
	var escapedValue interface{}
	require.NoError(t, json.Unmarshal(body, &originalValue), "解析原始 JSON 失败")
	require.NoError(t, json.Unmarshal(escaped, &escapedValue), "解析转义 JSON 失败")
	require.True(t, reflect.DeepEqual(originalValue, escapedValue), "转义改变了 JSON 语义\noriginal: %#v\n escaped: %#v", originalValue, escapedValue)
}

func TestBuildContentPolicyCompatibilityBodyNoMatch(t *testing.T) {
	body := []byte(`{"input":"normal request"}`)
	escaped, changed, err := buildContentPolicyCompatibilityBody(body)
	require.NoError(t, err, "构建兼容请求失败: %v", err)
	require.False(t, changed || !bytes.Equal(escaped, body), "不含非 ASCII 文本或审核错误码的请求不应被修改")
}

func TestBuildContentPolicyCompatibilityBodyPreservesSupplementaryRune(t *testing.T) {
	body := []byte(`{"input":"测试😀"}`)
	escaped, changed, err := buildContentPolicyCompatibilityBody(body)
	require.NoError(t, err, "构建兼容请求失败: %v", err)
	require.False(t, !changed || !bytes.Contains(escaped, []byte(`\ud83d\ude00`)), "补充平面字符未转成 JSON 代理对: %s", escaped)

	var originalValue interface{}
	var escapedValue interface{}
	require.NoError(t, json.Unmarshal(body, &originalValue), "解析原始 JSON 失败")
	require.NoError(t, json.Unmarshal(escaped, &escapedValue), "解析转义 JSON 失败")
	require.True(t, reflect.DeepEqual(originalValue, escapedValue), "转义改变了补充平面字符语义: %#v != %#v", originalValue, escapedValue)
}
