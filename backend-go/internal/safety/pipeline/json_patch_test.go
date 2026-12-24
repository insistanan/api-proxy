package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
)

func TestPatchJSONStringEdits_PreservesKeyOrderAndPrefixBytes(t *testing.T) {
	raw := []byte("{\n  \"model\": \"claude-sonnet-4\",\n  \"tools\": [{\"name\": \"bash\", \"input_schema\": {\"type\": \"object\"}}],\n  \"system\": \"You are helpful.\",\n  \"messages\": [\n    {\"role\": \"user\", \"content\": \"first turn unchanged\"},\n    {\"role\": \"user\", \"content\": \"call 13812345678 please\"}\n  ]\n}")

	patched, ok := patchJSONStringEdits(raw, []jsonStringEdit{
		{path: "messages[1].content", oldValue: "call 13812345678 please", newValue: "call MASKED_PHONE_AAAAAAAAAAAAA_END please"},
	})
	require.True(t, ok)

	// 未改写的前缀（包含非字母顺序键 model / tools / system / messages[0] 与原始缩进）必须逐字节保留。
	prefixBoundary := bytes.Index(raw, []byte(`"call 13812345678 please"`))
	require.Positive(t, prefixBoundary)
	require.Equal(t, string(raw[:prefixBoundary]), string(patched[:prefixBoundary]))
	require.Contains(t, string(patched), `"call MASKED_PHONE_AAAAAAAAAAAAA_END please"`)
}

func TestPatchJSONStringEdits_FallbackConditions(t *testing.T) {
	// 重复键必须回退。
	_, ok := patchJSONStringEdits([]byte(`{"a":"one","a":"two"}`), []jsonStringEdit{{path: "a", oldValue: "one", newValue: "x"}})
	require.False(t, ok)

	// 目标非字符串必须回退。
	_, ok = patchJSONStringEdits([]byte(`{"a":123}`), []jsonStringEdit{{path: "a", oldValue: "123", newValue: "x"}})
	require.False(t, ok)

	// 原文不匹配必须回退（防路径歧义误补丁）。
	_, ok = patchJSONStringEdits([]byte(`{"a.b":"secret","a":{"b":"other"}}`), []jsonStringEdit{{path: "a.b", oldValue: "secret", newValue: "MASKED"}})
	require.False(t, ok)

	// 嵌套 JSON 字符串或含特殊键名片段标记 NonPatchable=true 时直接回退。
	_, ok = patchChangedSegments([]byte(`{"arguments":"{\"host\":\"10.0.0.1\"}"}`), []SafetySegment{
		{Path: "arguments.host", Original: "10.0.0.1", Text: "MASKED", Mutable: true, Changed: true, NonPatchable: true},
	})
	require.False(t, ok)
}

func TestPreRequestHook_DottedToolKeyFallsBackSafely(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })

	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))

	// 点号键 "a.b" 带明确手机号上下文，确保检测命中、标记为 NonPatchable 并回退到完整重编码，
	// 同时同名嵌套路径 a.b 保持原值不被误改。
	rawBody := `{"z_first":true,"messages":[{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"cfg","input":{"a.b":"phone 13812345678","a":{"b":"keep-untouched"}}}]}]}`
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, NewContentSafetyPipeline(manager), HookContext{APIType: "messages"})
	req := httptest.NewRequest("POST", "/", strings.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/json")
	require.NoError(t, RunAttachedPreRequestHooks(context.Background(), c, req, "primary", "messages"))

	out, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.NotContains(t, string(out), "13812345678")
	// 回退重编码会按字典序重排顶层键，不再保留原始的 "z_first" 前缀顺序。
	require.False(t, strings.HasPrefix(string(out), `{"z_first":true,`), "期望触发 NonPatchable 回退重编码，实际输出: %s", out)

	var decoded struct {
		Messages []struct {
			Content []struct {
				Input map[string]interface{} `json:"input"`
			} `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal(out, &decoded))
	require.Len(t, decoded.Messages, 1)
	require.Len(t, decoded.Messages[0].Content, 1)
	input := decoded.Messages[0].Content[0].Input
	dottedVal, ok := input["a.b"].(string)
	require.True(t, ok)
	require.Contains(t, dottedVal, "MASKED_PHONE_")
	require.NotContains(t, dottedVal, "13812345678")
	nested, ok := input["a"].(map[string]interface{})
	require.True(t, ok)
	require.Equal(t, "keep-untouched", nested["b"])
}

func TestNestedJSONCommit_OnlyChangedContainers(t *testing.T) {
	const untouched = `{ "z": true, "a": "keep" }`
	values := []any{`{"a":"first","z":"last"}`, untouched}
	var segments []SafetySegment
	appendMutableJSONValue(&segments, "chat", safetySourceToolArgument, "arguments", values, "lookup", func(v any) { values = v.([]any) })
	for i := range segments {
		if segments[i].Text == "first" {
			segments[i].Text, segments[i].Changed = "masked", true
		}
	}
	changed, err := commitChanges(segments)
	require.NoError(t, err)
	require.True(t, changed)
	require.JSONEq(t, `{"a":"masked","z":"last"}`, values[0].(string))
	require.Equal(t, untouched, values[1])
}

func TestPreRequestHook_PreservesPromptCachePrefixBytes(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })

	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))

	rawBody := `{"z_first":true,"system":"system prompt stay byte-identical","messages":[{"role":"user","content":"history turn 1"},{"role":"user","content":"phone 13812345678"}]}`
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, NewContentSafetyPipeline(manager), HookContext{APIType: "messages"})
	req := httptest.NewRequest("POST", "/", strings.NewReader(rawBody))
	req.Header.Set("Content-Type", "application/json")
	require.NoError(t, RunAttachedPreRequestHooks(context.Background(), c, req, "primary", "messages"))

	out, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.NotContains(t, string(out), "13812345678")
	// 顶层键序 "z_first" -> "system" -> "messages" 在原地补丁下应完整保留，不因 map 重序列化重排。
	prefix := `{"z_first":true,"system":"system prompt stay byte-identical","messages":[{"role":"user","content":"history turn 1"},{"role":"user","content":`
	require.True(t, strings.HasPrefix(string(out), prefix), "实际输出: %s", out)
}
