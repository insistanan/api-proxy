package pipeline

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func TestReversibleRedactionCoversAllRequestProtocolsAndResponseFields(t *testing.T) {
	tests := []struct {
		protocol string
		body     string
		secrets  []string
	}{
		{protocol: "messages", body: `{"system":"phone 18012345523","messages":[{"role":"assistant","content":"email bot@example.com"},{"role":"user","content":[{"type":"tool_result","content":{"host":"10.0.0.8"}}]},{"role":"system","content":[{"type":"text","text":"email inline@example.com","cache_control":{"type":"ephemeral"}}]},{"role":"assistant","content":[{"type":"tool_use","name":"connect","input":{"dsn":"postgres://user:p4ssword@10.0.0.9/db"}}]}]}`, secrets: []string{"18012345523", "bot@example.com", "10.0.0.8", "inline@example.com", "postgres://user:p4ssword@10.0.0.9/db"}},
		{protocol: "chat", body: `{"messages":[{"role":"system","content":"phone 18012345523"},{"role":"assistant","content":"email bot@example.com","tool_calls":[{"index":0,"function":{"name":"connect","arguments":"{\"host\":\"10.0.0.8\"}"}}]},{"role":"tool","name":"connect","content":"postgres://user:p4ssword@10.0.0.9/db"}]}`, secrets: []string{"18012345523", "bot@example.com", "10.0.0.8", "postgres://user:p4ssword@10.0.0.9/db"}},
		{protocol: "responses", body: `{"instructions":"phone 18012345523","input":[{"role":"assistant","content":"email bot@example.com"},{"type":"function_call","name":"connect","arguments":"{\"host\":\"10.0.0.8\"}"},{"type":"function_call_output","output":"postgres://user:p4ssword@10.0.0.9/db"}]}`, secrets: []string{"18012345523", "bot@example.com", "10.0.0.8", "postgres://user:p4ssword@10.0.0.9/db"}},
		{protocol: "gemini", body: `{"systemInstruction":{"parts":[{"text":"phone 18012345523"}]},"contents":[{"role":"model","parts":[{"text":"email bot@example.com"}]},{"role":"user","parts":[{"functionCall":{"name":"connect","args":{"host":"10.0.0.8"}}},{"functionResponse":{"name":"connect","response":{"dsn":"postgres://user:p4ssword@10.0.0.9/db"}}}]}]}`, secrets: []string{"18012345523", "bot@example.com", "10.0.0.8", "postgres://user:p4ssword@10.0.0.9/db"}},
		{protocol: "gemini", body: `{"system_instruction":{"parts":[{"text":"phone 18012345523"}]},"contents":[{"role":"user","parts":[{"text":"hello"}]}]}`, secrets: []string{"18012345523"}},
		{protocol: "images", body: `{"model":"gpt-image-1","prompt":"phone 18012345523 at 10.0.0.8"}`, secrets: []string{"18012345523", "10.0.0.8"}},
	}

	for _, test := range tests {
		t.Run(test.protocol, func(t *testing.T) {
			configManager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
			require.NoError(t, err, "创建配置管理器失败: %v", err)
			defer configManager.Close()
			settings := configManager.GetSettings()
			settings.ContentSafety.Enabled = true
			settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
			settings.ContentSafety.SensitiveInfo.Enabled = true
			settings.ContentSafety.SensitiveInfo.EnabledRules = []string{
				config.SensitiveInfoRulePhone, config.SensitiveInfoRuleEmail, config.SensitiveInfoRuleIPAddress,
			}
			settings.ContentSafety.SensitiveInfo.IPMaskScope = config.SensitiveInfoIPMaskScopeAll
			settings.ContentSafety.Credential.Enabled = true
			settings.ContentSafety.Credential.EnabledRules = []string{config.CredentialRuleConnectionString}
			require.NoError(t, configManager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}), "更新设置失败")

			c := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(c, NewContentSafetyPipeline(configManager), HookContext{APIType: test.protocol})
			req := httptest.NewRequest("POST", "/", bytes.NewBufferString(test.body))
			req.Header.Set("Content-Type", "application/json")
			require.NoError(t, RunAttachedPreRequestHooks(context.Background(), c, req, "primary", test.protocol), "上行脱敏失败")
			upstreamBody, err := io.ReadAll(req.Body)
			require.NoError(t, err, "读取上游请求失败: %v", err)
			for _, secret := range test.secrets {
				require.False(t, bytes.Contains(upstreamBody, []byte(secret)), "敏感原文仍在上游请求中: %q body=%s", secret, upstreamBody)
			}
			placeholder := regexp.MustCompile(`\bMASKED_[A-Z0-9_]+_[A-Z2-7]{13}_(?:END|PRESERVE_EXACTLY)\b`).Find(upstreamBody)
			require.False(t, len(placeholder) == 0, "上游请求未包含语义占位符: %s", upstreamBody)
			attached, err := attachedPipelineFromContext(c)
			require.NoError(t, err, "读取请求映射仓失败: %v", err)
			expected := attached.vault.Restore(string(placeholder))
			response := []byte(`{"text":"` + string(placeholder) + `","tool":{"arguments":"` + string(placeholder) + `"}}`)
			restored, err := RunAttachedPostResponseHooks(context.Background(), c, response)
			require.NoError(t, err, "下行还原失败: %v", err)
			require.False(t, bytes.Contains(restored, placeholder) || strings.Count(string(restored), expected) != 2, "正文与工具参数未精确还原: %s", restored)
		})
	}
}

func TestIPMaskScope_OnlyNewRequestsUseChangedScope(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRuleIPAddress}
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	p := NewContentSafetyPipeline(manager)
	bind := func() *RequestBinding {
		c := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(c, p, HookContext{APIType: "messages"})
		t.Cleanup(func() { ClearAttachedSensitiveData(c) })
		return c
	}
	before := bind()
	settings.ContentSafety.SensitiveInfo.IPMaskScope = config.SensitiveInfoIPMaskScopeAll
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	after := bind()
	for _, c := range []*RequestBinding{after, before} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"messages":[{"role":"user","content":"IP 192.168.1.12"}]}`))
		req.Header.Set("Content-Type", "application/json")
		require.NoError(t, RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "messages"))
		data, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.Equal(t, c == before, bytes.Contains(data, []byte("192.168.1.12")))
		require.Equal(t, c == after, bytes.Contains(data, []byte("MASKED_")))
	}
}

func TestPersistentRedaction_ModeChangeUsesRequestSnapshot(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	dir := t.TempDir()
	store, err := sensitive.NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeBlock
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	pipeline := NewContentSafetyPipelineWithMappingStore(manager, &gateTestRecorder{}, nil, store)
	newRequest := func() *RequestBinding {
		c := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(c, pipeline, HookContext{APIType: "messages", RedactionScope: "test-session"})
		t.Cleanup(func() { ClearAttachedSensitiveData(c) })
		return c
	}
	blockRequest := newRequest()
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	maskRequest := newRequest()
	// 请求已绑定后再切回 block，已有请求仍应按 mask 处理并持久化。
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeBlock
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	for _, tc := range []struct {
		name string
		ctx  *RequestBinding
		mask bool
	}{
		{name: "切换前的阻断请求", ctx: blockRequest},
		{name: "切换后立即到达的脱敏请求", ctx: maskRequest, mask: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/", strings.NewReader(`{"messages":[{"role":"user","content":"电话 18012345523"}]}`))
			req.Header.Set("Content-Type", "application/json")
			err := RunAttachedPreRequestHooks(context.Background(), tc.ctx, req, "primary")
			if !tc.mask {
				require.NotNil(t, ContentSafetyErrorFrom(err))
				return
			}
			require.NoError(t, err)
			body, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			placeholder := regexp.MustCompile(`MASKED_PHONE_[A-Z2-7]{13}_(?:END|PRESERVE_EXACTLY)`).FindString(string(body))
			require.NotEmpty(t, placeholder)
			// 全新 Vault 只能从数据库找回原文，避免只验证同请求内存映射。
			restored := store.NewScopedVault(context.Background(), "test-session", nil).Restore(placeholder)
			require.Equal(t, "18012345523", restored)
			response, err := RunAttachedPostResponseHooks(context.Background(), tc.ctx, []byte(`{"text":"`+placeholder+`"}`))
			require.NoError(t, err)
			require.Contains(t, string(response), "18012345523")
			attached, err := attachedPipelineFromContext(tc.ctx)
			require.NoError(t, err)
			require.NoError(t, ensureAttachedStreamScanner(attached))
			require.NotNil(t, attached.responsePolicy)
			require.Equal(t, config.ContentSafetyModeMask, attached.responsePolicy.settings.SensitiveData.Mode)
		})
	}
}

func TestPersistentRedaction_RestoreMissUsesRequestIdentity(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRulePhone}
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	dir := t.TempDir()
	store, err := sensitive.NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	const body = `{"text":"MASKED_PHONE_AAAAAAAAAAAAA_PRESERVE_EXACTLY"}`
	for _, protocol := range []string{"messages", "responses", "chat", "gemini", "images"} {
		t.Run(protocol, func(t *testing.T) {
			recorder := &gateTestRecorder{}
			c := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(c, NewContentSafetyPipelineWithMappingStore(manager, recorder, nil, store), HookContext{APIType: protocol, RequestID: "request-1"})
			defer ClearAttachedSensitiveData(c)
			require.NoError(t, AssignAttachedConversation(context.Background(), c, "conversation-1"))
			for i := 0; i < 2; i++ {
				restored, err := RestoreAttachedResponseBody(c, []byte(body))
				require.NoError(t, err)
				require.JSONEq(t, body, string(restored))
			}
			require.Len(t, recorder.entries, 1)
			require.Equal(t, protocol, recorder.entries[0].APIType)
			require.Equal(t, "request-1", recorder.entries[0].RequestID)
			require.Equal(t, "conversation-1", recorder.entries[0].ConversationID)
			require.Equal(t, sensitive.BlockTypeRestoreMiss, recorder.entries[0].BlockType)
		})
	}
	t.Run("审计失败返回原始错误", func(t *testing.T) {
		cause := errors.New("审计存储不可用")
		c := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(c, NewContentSafetyPipelineWithMappingStore(manager, restoreMissFailureRecorder{cause}, nil, store), HookContext{APIType: "chat"})
		defer ClearAttachedSensitiveData(c)
		_, err := RestoreAttachedResponseBody(c, []byte(body))
		require.ErrorIs(t, err, cause)
	})
}

type restoreMissFailureRecorder struct{ err error }

func (r restoreMissFailureRecorder) Record(context.Context, sensitive.BlockedLog) (sensitive.BlockedLog, error) {
	return sensitive.BlockedLog{}, r.err
}

func TestMaskedLog_RepeatedRequestsLinkOnlyMatchedValue(t *testing.T) {
	dir := t.TempDir()
	manager, err := config.NewConfigManager(filepath.Join(dir, "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	mappings, err := sensitive.NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mappings.Close()) })
	logs, err := sensitive.NewBlockedStore(filepath.Join(dir, "blocked.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, logs.Close()) })
	settings := manager.GetSettings()
	settings.ContentSafety.Enabled = true
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeMask
	settings.ContentSafety.SensitiveInfo.Enabled = true
	settings.ContentSafety.SensitiveInfo.EnabledRules = []string{config.SensitiveInfoRuleEmail}
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))
	pipeline := NewContentSafetyPipelineWithMappingStore(manager, logs, nil, mappings)
	for _, name := range []string{"alpha", "alpha", "beta"} {
		c := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(c, pipeline, HookContext{APIType: "responses", ConversationID: "test", RedactionScope: "test"})
		body := `{"input":"contact ` + name + `@example.org"}`
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		require.NoError(t, RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "responses"))
		ClearAttachedSensitiveData(c)
	}
	page, err := logs.ListGroupEntries(t.Context(), sensitive.BlockedLogListOptions{}, "conversation:test")
	require.NoError(t, err)
	require.EqualValues(t, 2, page.Total)
	seen := map[string]int64{}
	for _, row := range page.Logs {
		require.True(t, row.CanReveal)
		require.NotContains(t, row.PromptSnippet, "@example.org")
		lookup, err := mappings.LookupPlaceholder(row.MaskRef)
		require.NoError(t, err)
		require.True(t, lookup.Found)
		seen[lookup.Original] = row.HitCount
	}
	const domain = "@example.org"
	require.Equal(t, map[string]int64{"alpha" + domain: 2, "beta" + domain: 1}, seen)
}
