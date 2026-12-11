package pipeline

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func TestContentSafetyErrors_PreserveProtocolEnvelopes(t *testing.T) {
	for _, test := range []struct {
		protocol, blocked, failed, event, terminator string
	}{
		{"messages", `{"type":"error","request_id":"request-1","error":{"type":"content_safety_error","code":"CREDENTIAL_BLOCKED","message":"请求被内容安全策略拦截 (credential)"}}`, `{"type":"error","request_id":"request-1","error":{"type":"api_error","code":"CONTENT_SAFETY_HOOK_ERROR","message":"内容安全检查失败"}}`, "error", "event: message_stop"},
		{"responses", `{"error":{"type":"content_safety_error","code":"CREDENTIAL_BLOCKED","message":"请求被内容安全策略拦截 (credential)","param":null}}`, `{"type":"error","code":"CONTENT_SAFETY_HOOK_ERROR","message":"内容安全检查失败","param":null}`, "error", "event: response.failed"},
		{"chat", `{"error":{"type":"content_safety_error","code":"CREDENTIAL_BLOCKED","message":"请求被内容安全策略拦截 (credential)","param":null}}`, `{"error":{"type":"api_error","code":"CONTENT_SAFETY_HOOK_ERROR","message":"内容安全检查失败","param":null}}`, "", "data: [DONE]"},
		{"images", `{"error":{"type":"content_safety_error","code":"CREDENTIAL_BLOCKED","message":"请求被内容安全策略拦截 (credential)","param":null}}`, `{"error":{"type":"api_error","code":"CONTENT_SAFETY_HOOK_ERROR","message":"内容安全检查失败","param":null}}`, "", ""},
		{"gemini", `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"请求被内容安全策略拦截 (credential)","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"CREDENTIAL_BLOCKED","domain":"api-proxy"}]}}`, `{"error":{"code":500,"status":"INTERNAL","message":"内容安全检查失败","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"CONTENT_SAFETY_HOOK_ERROR","domain":"api-proxy"}]}}`, "", ""},
	} {
		t.Run(test.protocol, func(t *testing.T) {
			binding := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(binding, &Pipeline{}, HookContext{APIType: test.protocol, RequestID: "request-1"})
			t.Cleanup(func() { ClearAttachedSensitiveData(binding) })
			blocked := &ContentSafetyError{BlockType: sensitive.BlockTypeCredential}
			payload, err := ContentSafetyJSON(binding, blocked)
			require.NoError(t, err)
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			require.JSONEq(t, test.blocked, string(body))
			for _, hookError := range []bool{false, true} {
				encoded, err := ContentSafetySSE(binding, blocked, hookError)
				require.NoError(t, err)
				first, rest, _ := strings.Cut(string(encoded), "\n\n")
				if test.event != "" {
					require.True(t, strings.HasPrefix(first, "event: "+test.event+"\n"))
				}
				_, data, found := strings.Cut(first, "data: ")
				require.True(t, found)
				expected := test.blocked
				if hookError {
					expected = test.failed
				} else if test.protocol == "responses" {
					expected = `{"type":"error","code":"CREDENTIAL_BLOCKED","message":"请求被内容安全策略拦截 (credential)","param":null}`
				}
				require.JSONEq(t, expected, data)
				require.True(t, strings.HasPrefix(rest, test.terminator))
			}
		})
	}
}
