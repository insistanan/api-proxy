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
	if err != nil {
		t.Fatal(err)
	}
	text := "文件 prefix" + original + "_suffix.txt"
	payload := map[string]interface{}{"messages": []interface{}{
		map[string]interface{}{"role": "user", "content": text},
	}}
	segments, err := extractSafetySegments("messages", payload)
	if err != nil {
		t.Fatal(err)
	}
	var prompts []string
	changed, err := applyContentSafetySegments(context.Background(), HookContext{
		APIType: "messages", redactionVault: vault,
	}, segments, snapshot, nil, &prompts, false)
	if err != nil {
		t.Fatalf("可改写的完整标识符应脱敏而非阻断: %v", err)
	}
	masked := payload["messages"].([]interface{})[0].(map[string]interface{})["content"].(string)
	if !changed || strings.Contains(masked, original) || len(prompts) != 1 || prompts[0] != masked {
		t.Fatalf("请求正文与观测文本必须一致脱敏: changed=%v masked=%q prompts=%q", changed, masked, prompts)
	}
	if err := vault.ValidateToolText(masked); err != nil {
		t.Fatalf("脱敏结果应可安全交付给工具: %v", err)
	}
	if restored := vault.Restore(masked); restored != text {
		t.Fatalf("完整标识符还原不一致: got=%q want=%q", restored, text)
	}
}

func TestKnownSensitiveIdentifier_PreRequestHookAcrossProtocols(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := manager.Close(); err != nil {
			t.Error(err)
		}
	})
	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveWord.Enabled = false
	settings.ContentSafety.SensitiveInfo.Enabled = false
	settings.ContentSafety.Credential.Enabled = true
	settings.ContentSafety.Credential.EnabledRules = []string{config.CredentialRuleAPIKey}
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	if err := manager.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	const original = "sk-1234567890abcdefghijklmnop"
	text := "API_KEY=" + original + "; 文件 prefix" + original + "_suffix.txt"
	quoted, err := json.Marshal(text)
	if err != nil {
		t.Fatal(err)
	}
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
			if err := RunAttachedPreRequestHooks(t.Context(), binding, req, "primary", scenario.protocol); err != nil {
				t.Fatalf("pre_request 应安全脱敏而非阻断: %v", err)
			}
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(body), original) || !strings.Contains(string(body), "MASKED_") {
				t.Fatalf("上游请求必须已脱敏: %s", body)
			}
			restored, err := RestoreAttachedResponseBody(binding, body)
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal(restored, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(scenario.body), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("请求中的正文必须可完整还原: got=%s want=%s", restored, scenario.body)
			}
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
			segments := []SafetySegment{{Source: safetySourceUser, Text: text, Mutable: scenario.mutable, Signed: scenario.signed}}
			var prompts []string
			_, err := applyContentSafetySegments(t.Context(), HookContext{redactionVault: vault}, segments, snapshot, nil, &prompts, false)
			var safetyErr *ContentSafetyError
			if !errors.As(err, &safetyErr) || safetyErr.RuleName != "known_sensitive_immutable" {
				t.Fatalf("不可改写字段必须继续阻断: %v", err)
			}
			if segments[0].Text != text || len(prompts) != 0 {
				t.Fatal("阻断时不得提交改写文本或提示词")
			}
		})
	}
}
