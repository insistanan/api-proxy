package pipeline

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func responsesMaskPipeline(t *testing.T) *Pipeline {
	t.Helper()
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone, config.SensitiveInfoRuleEmail}
	settings.ContentSafety.SensitiveWord.Enabled = false
	settings.ContentSafety.Credential.Enabled = false
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	return NewContentSafetyPipeline(manager)
}

func BenchmarkResponsesSafetyExtract(b *testing.B) {
	var root map[string]any
	if err := json.Unmarshal([]byte(`{"instructions":"Follow the task","input":[{"role":"user","content":[{"type":"input_text","text":"Read source code"}]},{"type":"function_call","name":"shell","call_id":"c1","arguments":"{\"command\":\"rg MASKED_ backend-go\"}"},{"type":"function_call_output","call_id":"c1","output":"ordinary source code"}]}`), &root); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		segments, err := extractSafetySegments("responses", root)
		if err != nil {
			b.Fatal(err)
		}
		if len(segments) != 5 {
			b.Fatalf("片段数量=%d", len(segments))
		}
	}
}

func TestResponsesRequestRedaction_NativeItemsRoundTrip(t *testing.T) {
	pipeline := responsesMaskPipeline(t)
	const secret = "contact@example.test"
	for _, tc := range []struct {
		kind, fields, source, tool string
	}{
		{"local_shell_call", `"action":{"type":"exec","command":["echo","18012345523"],"env":{"CONTACT":"18012345523"}}`, safetySourceToolArgument, "local_shell"},
		{"shell_call", `"action":{"commands":["echo 18012345523"]}`, safetySourceToolArgument, "shell"},
		{"apply_patch_call", `"operation":{"type":"update_file","path":"notes.txt","diff":"+18012345523"}`, safetySourceToolArgument, "apply_patch"},
		{"mcp_call", `"name":"lookup","arguments":"{\"phone\":\"18012345523\"}"`, safetySourceToolArgument, "lookup"},
		{"computer_call", `"action":{"type":"type","text":"18012345523"}`, safetySourceToolArgument, "computer"},
		{"code_interpreter_call", `"code":"print('18012345523')"`, safetySourceToolArgument, "code_interpreter"},
		{"tool_search_call", `"arguments":{"query":"18012345523"},"input":"18012345523"`, safetySourceToolArgument, "tool_search"},
		{"web_search_call", `"action":{"query":"18012345523"}`, safetySourceToolArgument, "web_search"},
		{"file_search_call", `"queries":["18012345523"]`, safetySourceToolArgument, "file_search"},
		{"mcp_approval_request", `"name":"lookup","arguments":"{\"phone\":\"18012345523\"}"`, safetySourceToolArgument, "lookup"},
		{"mcp_approval_response", `"reason":"18012345523"`, safetySourceToolArgument, "mcp_approval_response"},
		{"mcp_list_tools", `"tools":[{"description":"18012345523"}]`, safetySourceSystem, ""},
		{"additional_tools", `"role":"developer","tools":[{"type":"namespace","name":"workspace","description":"18012345523","tools":[{"type":"function","name":"inspect","description":"18012345523","parameters":{"type":"object","properties":{"path":{"type":"string","description":"18012345523"}}}}]}]`, safetySourceSystem, ""},
		{"mcp_call", `"name":"lookup","output":"18012345523"`, safetySourceToolResult, "lookup"},
		{"code_interpreter_call", `"outputs":[{"text":"18012345523"}]`, safetySourceToolResult, "code_interpreter"},
		{"file_search_call", `"results":[{"text":"18012345523"}]`, safetySourceToolResult, "file_search"},
		{"local_shell_call_output", `"output":"18012345523"`, safetySourceToolResult, "local_shell"},
		{"shell_call_output", `"output":[{"stdout":"18012345523","stderr":"18012345523"}]`, safetySourceToolResult, "shell"},
		{"apply_patch_call_output", `"output":"18012345523"`, safetySourceToolResult, "apply_patch"},
		{"mcp_call_output", `"output":{"text":"18012345523"}`, safetySourceToolResult, "mcp"},
		{"computer_call_output", `"output":{"text":"18012345523"}`, safetySourceToolResult, "computer"},
		{"code_interpreter_call_output", `"output":{"text":"18012345523"}`, safetySourceToolResult, "code_interpreter"},
		{"input_file", `"filename":"18012345523.txt","file_url":"https://example.test/18012345523","text":"18012345523","file_data":"encoded-payload"`, safetySourceUser, ""},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			// 邮箱不依赖 phone/contact 等邻近语境，确保每个业务字段独立命中。
			tc.fields = strings.ReplaceAll(tc.fields, "18012345523", secret)
			body := `{"input":[{"type":"` + tc.kind + `","call_id":"c1",` + tc.fields + `}]}`
			var root map[string]any
			require.NoError(t, json.Unmarshal([]byte(body), &root))
			segments, err := extractSafetySegments("responses", root)
			require.NoError(t, err)
			found := false
			for _, segment := range segments {
				if strings.Contains(segment.Text, secret) {
					found = true
					require.Equal(t, tc.source, segment.Source)
					require.Equal(t, tc.tool, segment.ToolName)
				}
			}
			require.True(t, found, "敏感业务字段必须被提取")
			binding := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(binding, pipeline, HookContext{APIType: "responses"})
			t.Cleanup(func() { ClearAttachedSensitiveData(binding) })
			req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			require.NoError(t, RunAttachedPreRequestHooks(t.Context(), binding, req, "primary", "responses"))
			masked, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.NotContains(t, string(masked), secret)
			require.Contains(t, string(masked), "MASKED_EMAIL_")
			restored, err := RestoreAttachedResponseBody(binding, masked)
			require.NoError(t, err)
			require.JSONEq(t, body, string(restored))
		})
	}
}

func TestResponsesRequestRedaction_UnknownItemsFailClosed(t *testing.T) {
	pipeline := responsesMaskPipeline(t)
	for _, input := range []string{
		`[{"type":"future_tool_call","input":"18012345523"}]`,
		`[{"type":"future_tool_call","role":"user","content":"18012345523"}]`,
		`[{"type":"18012345523","content":"secret"}]`,
		`[{"type":"message","role":"future","content":"18012345523"}]`,
		`["18012345523"]`,
		`{"text":"18012345523"}`,
	} {
		t.Run(input, func(t *testing.T) {
			binding := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(binding, pipeline, HookContext{APIType: "responses"})
			req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"input":`+input+`}`))
			req.Header.Set("Content-Type", "application/json")
			err := RunAttachedPreRequestHooks(t.Context(), binding, req, "primary", "responses")
			require.ErrorContains(t, err, "内容安全")
			require.NotContains(t, err.Error(), "18012345523", "错误不能回显业务原文")
		})
	}
}

func TestResponsesRequestRedaction_FilesAndImmutableFields(t *testing.T) {
	pipeline := responsesMaskPipeline(t)
	for _, tc := range []struct {
		name, body string
		reject     bool
	}{
		{"nested_file", `{"input":[{"role":"user","content":[{"type":"input_file","filename":"contact@example.test","file_data":"opaque-attachment"}]}]}`, false},
		{"schema_default", `{"input":[{"type":"mcp_list_tools","tools":[{"input_schema":{"default":"contact@example.test"}}]}]}`, true},
		{"numeric_phone", `{"input":[{"type":"local_shell_call","action":{"phone":18012345523}}]}`, true},
		{"business_key", `{"input":[{"type":"shell_call","action":{"contact@example.test":"value"}}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(binding, pipeline, HookContext{APIType: "responses"})
			t.Cleanup(func() { ClearAttachedSensitiveData(binding) })
			req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			err := RunAttachedPreRequestHooks(t.Context(), binding, req, "primary", "responses")
			if tc.reject {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			masked, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.NotContains(t, string(masked), "contact@example.test")
			require.Contains(t, string(masked), "opaque-attachment")
			restored, err := RestoreAttachedResponseBody(binding, masked)
			require.NoError(t, err)
			require.JSONEq(t, tc.body, string(restored))
		})
	}
}

func TestSignedStreamToolRestore_PlaceholderBoundary(t *testing.T) {
	for _, tc := range []struct {
		text   string
		reject bool
	}{
		{"rg MASKED_ MASKED_SECRET_REDACTED MASKED_FOO_BAR", false},
		{"MASKED_SECRET_AAAAAAAAAAAAA_END", true},
		{"MASKED_SECRET_AAAAAAAAAAAA_EN", true},
	} {
		t.Run(tc.text, func(t *testing.T) {
			binding := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(binding, responsesMaskPipeline(t), HookContext{APIType: "gemini"})
			t.Cleanup(func() { ClearAttachedSensitiveData(binding) })
			attached, err := attachedPipelineFromContext(binding)
			require.NoError(t, err)
			maskTestValue(t, attached.vault, "EMAIL", "contact@example.test")
			body, err := json.Marshal(map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{map[string]any{"thoughtSignature": "signed", "functionCall": map[string]any{"name": "shell", "args": map[string]string{"command": tc.text}}}}}}}})
			require.NoError(t, err)
			event := "data: " + string(body) + "\n\n"
			sent, err := RestoreAttachedSSEEvent(binding, event)
			if tc.reject {
				require.Error(t, err)
				require.Empty(t, sent)
			} else {
				require.NoError(t, err)
				require.Equal(t, event, sent)
			}
		})
	}
}

func TestResponsesToolDelivery_LiteralAndPlaceholder(t *testing.T) {
	pipeline := responsesMaskPipeline(t)
	for _, kind := range []string{"function_call", "custom_tool_call"} {
		for _, stream := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: "/body", true: "/stream"}[stream], func(t *testing.T) {
				for _, reject := range []bool{false, true} {
					binding := &RequestBinding{Ctx: t.Context()}
					AttachHookPipeline(binding, pipeline, HookContext{APIType: "responses"})
					attached, err := attachedPipelineFromContext(binding)
					require.NoError(t, err)
					require.Equal(t, config.ContentSafetyModeMask, attached.metadata.safetySettings.SensitiveData.Mode)
					require.True(t, attached.metadata.safetySettings.SensitiveInfo.Enabled)
					placeholder := maskTestValue(t, attached.vault, "PHONE", "18012345523")
					if reject {
						placeholder = strings.TrimSuffix(placeholder, "D")
					}
					text := "rg MASKED_ MASKED_SECRET_REDACTED MASKED_FOO_BAR; " + placeholder
					item := map[string]any{"type": kind, "name": "apply_patch", "call_id": "c1"}
					field := "input"
					value := text
					if kind == "function_call" {
						field = "arguments"
						encoded, err := json.Marshal(map[string]string{"command": text})
						require.NoError(t, err)
						value = string(encoded)
					}
					item[field] = value
					var restored []byte
					if stream {
						// 先交半段，再用完整工具结束快照触发校验与交付。
						var first string
						if kind == "function_call" {
							err = FeedAttachedStreamToolArgumentsForKey(binding, "responses.tool.0", value[:len(value)/2], "apply_patch")
							first = "response.function_call_arguments.delta"
						} else {
							err = FeedAttachedStreamToolInput(binding, "responses.tool.0", value[:len(value)/2], false, "apply_patch")
							first = "response.custom_tool_call_input.delta"
						}
						require.NoError(t, err)
						delta, marshalErr := json.Marshal(map[string]any{"type": first, "output_index": 0, "delta": value[:len(value)/2]})
						require.NoError(t, marshalErr)
						pending, restoreErr := RestoreAttachedSSEEvent(binding, "data: "+string(delta)+"\n\n")
						require.NoError(t, restoreErr)
						require.Empty(t, pending, "完整工具校验前不得交付")
						if kind == "function_call" {
							err = FeedAttachedStreamToolArgumentsSnapshot(binding, "responses.tool.0", value, "apply_patch")
						} else {
							err = FeedAttachedStreamToolInput(binding, "responses.tool.0", value, true, "apply_patch")
						}
						if err == nil {
							done, marshalErr := json.Marshal(map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
							require.NoError(t, marshalErr)
							var sent string
							sent, err = RestoreAttachedSSEEvent(binding, "data: "+string(done)+"\n\n")
							restored = []byte(sent)
						}
					} else {
						body, marshalErr := json.Marshal(map[string]any{"output": []any{item}})
						require.NoError(t, marshalErr)
						restored, err = RunAttachedPostResponseHooks(t.Context(), binding, body)
					}
					if reject {
						require.Error(t, err)
					} else {
						require.NoError(t, err)
						require.Contains(t, string(restored), "18012345523")
						require.Contains(t, string(restored), "MASKED_SECRET_REDACTED")
						require.NotContains(t, string(restored), placeholder)
					}
					ClearAttachedSensitiveData(binding)
				}
			})
		}
	}
}
