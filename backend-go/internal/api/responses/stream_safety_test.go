package responses

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/api/common"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/pipeline"
)

func responsesSafetyRun(t *testing.T) (*responsesStreamRun, string) {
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
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	binding := common.SafetyContext(c)
	pipeline.AttachHookPipeline(binding, pipeline.NewContentSafetyPipeline(manager), pipeline.HookContext{APIType: "responses", Stream: true})
	t.Cleanup(func() { pipeline.ClearAttachedSensitiveData(binding) })
	req := httptest.NewRequest("POST", "/v1/responses", strings.NewReader(`{"input":"contact@example.test"}`))
	req.Header.Set("Content-Type", "application/json")
	require.NoError(t, pipeline.RunAttachedPreRequestHooks(t.Context(), binding, req, "primary", "responses"))
	body, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	placeholder := regexp.MustCompile(`MASKED_EMAIL_[A-Z2-7]{13}_END`).FindString(string(body))
	require.NotEmpty(t, placeholder)
	return &responsesStreamRun{in: responsesStreamInput{GinCtx: c}}, placeholder
}

func safetyEvent(t *testing.T, payload map[string]any) string {
	t.Helper()
	body, err := json.Marshal(payload)
	require.NoError(t, err)
	return "data: " + string(body) + "\n\n"
}

func TestResponsesStreamSafety_ToolArgumentsBeforeDelivery(t *testing.T) {
	for _, kind := range []string{"function_call", "custom_tool_call", "tool_search_call"} {
		for _, reject := range []bool{false, true} {
			t.Run(kind+map[bool]string{false: "/restore", true: "/reject"}[reject], func(t *testing.T) {
				run, placeholder := responsesSafetyRun(t)
				if reject {
					placeholder = strings.TrimSuffix(placeholder, "D")
				}
				text := "rg MASKED_ MASKED_SECRET_REDACTED MASKED_FOO_BAR; " + placeholder
				item := map[string]any{"type": kind, "name": "apply_patch", "call_id": "c1"}
				field, deltaKind := "arguments", "response.function_call_arguments.delta"
				var value any
				switch kind {
				case "custom_tool_call":
					field, deltaKind, value = "input", "response.custom_tool_call_input.delta", text
				case "tool_search_call":
					value = map[string]string{"query": text}
				default:
					encoded, err := json.Marshal(map[string]string{"command": text})
					require.NoError(t, err)
					value = string(encoded)
				}
				if kind != "tool_search_call" {
					// 通过 API 的真实事件提取入口喂半段参数，尚未校验时不得交付。
					encoded := value.(string)
					delta := safetyEvent(t, map[string]any{"type": deltaKind, "output_index": 0, "delta": encoded[:len(encoded)/2]})
					pending, err := run.prepareEventForClient(delta, deltaKind)
					require.NoError(t, err)
					require.Empty(t, pending)
				}
				item[field] = value
				done := safetyEvent(t, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
				sent, err := run.prepareEventForClient(done, "response.output_item.done")
				if reject {
					require.Error(t, err)
					require.Empty(t, sent)
				} else {
					require.NoError(t, err)
					require.Contains(t, sent, "contact@example.test")
					require.Contains(t, sent, "MASKED_SECRET_REDACTED")
					require.NotContains(t, sent, placeholder)
				}
			})
		}
	}
}

func TestResponsesStreamSafety_ToolSearchInputAndTerminalSnapshots(t *testing.T) {
	for _, eventType := range []string{"response.output_item.done", "response.completed", "response.incomplete"} {
		t.Run(eventType, func(t *testing.T) {
			run, _ := responsesSafetyRun(t)
			item := map[string]any{"type": "tool_search_call", "arguments": map[string]string{"query": "ordinary"}, "input": "MASKED_SECRET_AAAAAAAAAAAAA_END"}
			payload := map[string]any{"type": eventType, "output_index": 0, "item": item}
			if eventType != "response.output_item.done" {
				payload = map[string]any{"type": eventType, "response": map[string]any{"output": []any{item}}}
			}
			event := safetyEvent(t, payload)
			_, fragments, err := extractResponsesStreamSafetyFragments(event)
			require.NoError(t, err)
			require.Len(t, fragments, 1)
			require.Equal(t, "tool_search", fragments[0].name)
			require.True(t, fragments[0].snapshot)
			err = pipeline.FeedAttachedStreamToolArgumentsSnapshot(common.SafetyContext(run.in.GinCtx), fragments[0].key, fragments[0].fragment, fragments[0].name)
			require.Error(t, err, "arguments 不能遮蔽 input 中的未授权占位符")
		})
	}
}
