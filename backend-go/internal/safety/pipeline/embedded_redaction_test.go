package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKnownSensitiveIdentifier_MasksAndRestoresWholeIdentifier(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveWord.Enabled = false
	settings.SensitiveInfo.Enabled = true
	settings.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	settings.Credential.Enabled = false
	settings.SensitiveData.Mode = config.ContentSafetyModeMask
	snapshot := newContentSafetySnapshotForTest(t, settings)
	vault := sensitive.NewVault()
	const original = "sk-test-0123456789abcdef"
	_, err := vault.Mask(original, []sensitive.RedactionMatch{{
		Type: "API_TOKEN", Rule: "api_key", Original: original, Start: 0, End: len(original),
	}})
	require.NoError(t, err)
	text := "文件 prefix" + original + "_suffix.txt"
	payload := map[string]interface{}{"messages": []interface{}{
		map[string]interface{}{"role": "user", "content": text},
	}}
	segments, err := extractSafetySegments("messages", payload)
	require.NoError(t, err)
	changed, err := applyContentSafetySegments(context.Background(), HookContext{
		APIType: "messages", redactionVault: vault,
	}, segments, snapshot, nil, false)
	require.NoError(t, err, "可改写的完整标识符应脱敏而非阻断: %v", err)
	masked := payload["messages"].([]interface{})[0].(map[string]interface{})["content"].(string)
	require.True(t, changed)
	require.NotContains(t, masked, original)
	require.Equal(t, segments[0].Text, masked)
	require.NoError(t, vault.ValidateToolText(masked), "脱敏结果应可安全交付给工具")
	if restored := vault.Restore(masked); restored != text {
		t.Fatalf("完整标识符还原不一致: got=%q want=%q", restored, text)
	}
}

func TestKnownSensitiveIdentifier_PreRequestHookAcrossProtocols(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, manager.Close())
	})
	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveWord.Enabled = false
	settings.ContentSafety.SensitiveInfo.Enabled = false
	settings.ContentSafety.Credential.Enabled = true
	settings.ContentSafety.Credential.EnabledRules = []string{config.CredentialRuleAPIKey}
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	const original = "sk-1234567890abcdefghijklmnop"
	text := "API_KEY=" + original + "; 文件 prefix" + original + "_suffix.txt"
	quoted, err := json.Marshal(text)
	require.NoError(t, err)
	for _, scenario := range []struct{ protocol, body string }{
		{"messages", `{"messages":[{"role":"user","content":` + string(quoted) + `}]}`},
		{"chat", `{"messages":[{"role":"user","content":` + string(quoted) + `}]}`},
		{"responses", `{"input":[{"role":"user","content":` + string(quoted) + `}]}`},
		{"gemini", `{"contents":[{"role":"user","parts":[{"text":` + string(quoted) + `}]}]}`},
	} {
		t.Run(scenario.protocol, func(t *testing.T) {
			binding := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(binding, NewContentSafetyPipeline(manager), HookContext{APIType: scenario.protocol})
			defer ClearAttachedSensitiveData(binding)
			req := httptest.NewRequest("POST", "/", strings.NewReader(scenario.body))
			req.Header.Set("Content-Type", "application/json")
			require.NoError(t, RunAttachedPreRequestHooks(t.Context(), binding, req, "primary", scenario.protocol), "pre_request 应安全脱敏而非阻断")
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.False(t, strings.Contains(string(body), original) || !strings.Contains(string(body), "MASKED_"), "上游请求必须已脱敏: %s", body)
			restored, err := RestoreAttachedResponseBody(binding, body)
			require.NoError(t, err)
			var got, want any
			require.NoError(t, json.Unmarshal(restored, &got))
			require.NoError(t, json.Unmarshal([]byte(scenario.body), &want))
			require.Falsef(t, !reflect.DeepEqual(got, want), "请求中的正文必须可完整还原: got=%s want=%s", restored, scenario.body)
		})
	}
}

func TestKnownSensitiveIdentifier_ImmutableOrSignedStillBlocked(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.SensitiveWord.Enabled = false
	settings.SensitiveInfo.Enabled = true
	settings.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	settings.Credential.Enabled = false
	settings.SensitiveData.Mode = config.ContentSafetyModeMask
	snapshot := newContentSafetySnapshotForTest(t, settings)
	for _, scenario := range []struct {
		name    string
		mutable bool
		signed  bool
	}{
		{name: "immutable"},
		{name: "signed", mutable: true, signed: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			vault := sensitive.NewVault()
			const original = "sk-test-0123456789abcdef"
			if _, err := vault.Mask(original, []sensitive.RedactionMatch{{
				Type: "API_TOKEN", Rule: "api_key", Original: original, Start: 0, End: len(original),
			}}); err != nil {
				t.Fatal(err)
			}
			text := "prefix" + original + "_suffix"
			segments := []SafetySegment{{Source: safetySourceUser, Path: "messages[0].content", Original: text, Text: text, Mutable: scenario.mutable, Signed: scenario.signed}}
			_, err := applyContentSafetySegments(t.Context(), HookContext{redactionVault: vault}, segments, snapshot, nil, false)
			var safetyErr *ContentSafetyError
			require.False(t, !errors.As(err, &safetyErr) || safetyErr.RuleName != "known_sensitive_immutable", "不可改写字段必须继续阻断: %v", err)
			require.Contains(t, safetyErr.Snippet, "source=user path=messages[0].content", "拦截记录必须写明命中位置")
			// 原值嵌入标识符时按完整标识符生成 SENSITIVE 占位符。
			require.Contains(t, safetyErr.Snippet, "SENSITIVE", "拦截记录必须写明命中的占位符类型")
			require.NotContains(t, safetyErr.Snippet, original, "拦截记录不得写入已知原值")
			require.Equal(t, text, segments[0].Text, "阻断时不得提交改写文本")
		})
	}
}
