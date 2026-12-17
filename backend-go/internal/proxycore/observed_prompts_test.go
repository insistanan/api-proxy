package proxycore

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/dialogue/conversation"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/protocol/types"
	"insistanan/api-proxy/internal/safety/pipeline"
)

func extractObservedPrompts(t *testing.T, protocol, body string) []string {
	t.Helper()
	data := []byte(body)
	switch protocol {
	case "messages":
		var req types.ClaudeRequest
		require.NoError(t, json.Unmarshal(data, &req))
		return ExtractPromptsFromClaude(req.Messages)
	case "chat":
		var req types.OpenAIRequest
		require.NoError(t, json.Unmarshal(data, &req))
		return ExtractPromptsFromOpenAI(req.Messages)
	case "gemini":
		var req types.GeminiRequest
		require.NoError(t, json.Unmarshal(data, &req))
		return ExtractPromptsFromGemini(req.Contents)
	case "responses":
		var req struct {
			Input []types.ResponsesItem `json:"input"`
		}
		require.NoError(t, json.Unmarshal(data, &req))
		var prompts []string
		for _, item := range req.Input {
			prompts = AppendResponsesItemPrompts(prompts, item)
		}
		return prompts
	case "images":
		return ExtractPromptJSONFieldPrompts(data, "prompt")
	default:
		t.Fatalf("未知协议 %s", protocol)
		return nil
	}
}

func TestObservedPrompts_DisabledChecksPreserveRoleSelection(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	p := pipeline.NewContentSafetyPipeline(manager)
	for _, tc := range []struct{ protocol, body, want string }{
		{"messages", `{"system":"system","messages":[{"role":"assistant","content":"history"}]}`, ""},
		{"chat", `{"messages":[{"role":"tool","tool_call_id":"c1","content":"output"}]}`, ""},
		{"responses", `{"input":[{"type":"function_call_output","call_id":"c1","output":"output"}]}`, ""},
		{"gemini", `{"contents":[{"role":"model","parts":[{"text":"history"}]}]}`, ""},
		{"images", `{"prompt":"reader@example.org"}`, "reader@example.org"},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			prompts := extractObservedPrompts(t, tc.protocol, tc.body)
			req := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
			c := NewProxyContext(req, nil)
			pipeline.AttachHookPipeline(c, p, pipeline.HookContext{APIType: tc.protocol})
			defer pipeline.ClearAttachedSensitiveData(c)
			require.NoError(t, pipeline.RunAttachedPreRequestHooks(t.Context(), c, req, "primary", tc.protocol))
			_, prepared := pipeline.PreparedRequestBody(req)
			require.False(t, prepared)
			require.NoError(t, maskObservedPrompts(c, prompts))
			if tc.want == "" {
				require.Empty(t, prompts)
			} else {
				require.Equal(t, []string{tc.want}, prompts)
			}
			require.Equal(t, tc.want, requestPromptPreview(scheduler.ChannelKind(tc.protocol), prompts, []byte(tc.body)))
		})
	}
}

func newEmailSafetyPipeline(t testing.TB) *pipeline.Pipeline {
	t.Helper()
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRuleEmail}
	require.NoError(t, manager.UpdateSettings(settings))
	return pipeline.NewContentSafetyPipeline(manager)
}

func TestObservedPrompts_RetryKeepsConversationAndPreviewMasked(t *testing.T) {
	p := newEmailSafetyPipeline(t)
	const prompt = "联系 reader@example.org"
	for _, tc := range []struct{ protocol, body string }{
		{"messages", `{"system":"system","messages":[{"role":"assistant","content":"history"},{"role":"user","content":"` + prompt + `"}]}`},
		{"chat", `{"messages":[{"role":"system","content":"system"},{"role":"user","content":"` + prompt + `"},{"role":"tool","tool_call_id":"c1","content":"output"}]}`},
		{"gemini", `{"contents":[{"role":"model","parts":[{"text":"history"}]},{"role":"user","parts":[{"text":"` + prompt + `"}]}]}`},
		{"responses", `{"input":[{"type":"message","role":"user","content":"` + prompt + `"},{"type":"function_call_output","call_id":"c1","output":"output"}]}`},
		{"images", `{"prompt":"` + prompt + `"}`},
	} {
		t.Run(tc.protocol, func(t *testing.T) {
			registry := conversation.NewRegistry()
			t.Cleanup(func() { require.NoError(t, registry.Stop()) })
			kind := scheduler.ChannelKind(tc.protocol)
			prompts := extractObservedPrompts(t, tc.protocol, tc.body)
			require.Equal(t, []string{prompt}, prompts)
			c := NewProxyContext(httptest.NewRequest("POST", "/", strings.NewReader(tc.body)), nil)
			pipeline.AttachHookPipeline(c, p, pipeline.HookContext{APIType: tc.protocol})
			defer pipeline.ClearAttachedSensitiveData(c)
			var body []byte
			for _, channel := range []string{"primary", "retry"} {
				req := httptest.NewRequest("POST", "/", strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				require.NoError(t, pipeline.RunAttachedPreRequestHooks(t.Context(), c, req, channel, tc.protocol))
				prepared, ok := pipeline.PreparedRequestBody(req)
				require.True(t, ok)
				require.NotContains(t, string(prepared), "reader@example.org")
				if body != nil {
					require.Equal(t, body, prepared)
				}
				body = prepared
			}
			require.NoError(t, maskObservedPrompts(c, prompts))
			id, err := ObserveConversationRequest(t.Context(), registry, kind, conversation.Identity{ExplicitID: "example"}, conversation.Transcript{}, "demo", prompts, nil, false)
			require.NoError(t, err)
			record, err := registry.Lookup(t.Context(), id)
			require.NoError(t, err)
			require.NotNil(t, record)
			require.Equal(t, prompts, record.Prompts)
			for _, text := range []string{record.FirstPrompt, requestPromptPreview(kind, prompts, body)} {
				require.Contains(t, text, "联系")
				require.NotContains(t, text, "reader@example.org")
				require.Contains(t, text, "MASKED_EMAIL_REDACTED")
			}
		})
	}
}
