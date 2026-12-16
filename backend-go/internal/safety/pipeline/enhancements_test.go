package pipeline

import (
	"context"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func TestWildcardAllowlist_MatchesAndValidates(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.Allowlist.Enabled = true
	settings.Allowlist.Entries = []string{"sk-demo-*", "*@example.com", "10.0.*"}
	require.NoError(t, config.ValidateContentSafetyConfig(settings))

	index := buildAllowlistIndex(settings)
	require.True(t, index.allows("sk-demo-abcdef12345678901234"))
	require.True(t, index.allows("alice@example.com"))
	require.True(t, index.allows("10.0.1.25"))
	require.False(t, index.allows("sk-live-abcdef12345678901234"))
	require.False(t, index.allows("alice@real-corp.org"))

	// 纯通配符必须被配置校验拒绝，防止一键关闭全部内容检测。
	for _, invalid := range []string{"*", "**"} {
		bad := settings
		bad.Allowlist.Entries = []string{invalid}
		require.Error(t, config.ValidateContentSafetyConfig(bad), "条目 %q 应被拒绝", invalid)
	}
}

func TestBlockMode_RecordsIsolatedAuditRevealRef(t *testing.T) {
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
	settings.ContentSafety.SensitiveData.Mode = config.ContentSafetyModeBlock
	settings.ContentSafety.Credential.Enabled = true
	settings.ContentSafety.Credential.EnabledRules = []string{config.CredentialRuleAPIKey}
	require.NoError(t, manager.UpdateSettings(settings))

	p := NewContentSafetyPipelineWithMappingStore(manager, logs, nil, mappings)
	secret := "sk-ant-api03-abcdefghijklmnopqrstuvwx"

	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, p, HookContext{APIType: "messages", ConversationID: "conv-block", RedactionScope: "conv-block"})
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"messages":[{"role":"user","content":"use `+secret+`"}]}`))
	req.Header.Set("Content-Type", "application/json")
	err = RunAttachedPreRequestHooks(context.Background(), c, req, "primary", "messages")
	require.Error(t, err)
	require.NotNil(t, ContentSafetyErrorFrom(err))
	ClearAttachedSensitiveData(c)

	page, err := logs.ListGroupEntries(t.Context(), sensitive.BlockedLogListOptions{}, "conversation:conv-block")
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)
	row := page.Logs[0]
	require.True(t, row.CanReveal)
	require.True(t, strings.HasPrefix(row.MaskRef, "AUDIT_"))
	require.NotContains(t, row.PromptSnippet, secret)

	lookup, err := mappings.LookupRevealRef(row.MaskRef)
	require.NoError(t, err)
	require.True(t, lookup.Found)
	require.Equal(t, secret, lookup.Original)

	// 阻断原文不进入可逆还原库，会话 Vault 无法还原该引用。
	vault := mappings.NewScopedVault(context.Background(), "conv-block", nil)
	require.Equal(t, row.MaskRef, vault.Restore(row.MaskRef))
}

func TestMaskMode_MultiHitRecordsAllRefsAndKnownCleanInvalidatesOnNewSecret(t *testing.T) {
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
	settings.ContentSafety.Credential.Enabled = true
	settings.ContentSafety.Credential.EnabledRules = []string{config.CredentialRuleNamedSecret}
	require.NoError(t, manager.UpdateSettings(settings))

	p := NewContentSafetyPipelineWithMappingStore(manager, logs, nil, mappings)
	historyText := strings.Repeat("safe coding context with token placeholder reference ", 3) + "and raw value s3cr3tVal99"

	// 第一轮：同一片段命中两个邮箱，且历史段里有一个裸字面量（尚无字段语境，不会触发 named_secret）。
	runTurn := func(body string) string {
		c := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(c, p, HookContext{APIType: "messages", ConversationID: "conv-multi", RedactionScope: "conv-multi"})
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		require.NoError(t, RunAttachedPreRequestHooks(context.Background(), c, req, "primary", "messages"))
		out, readErr := io.ReadAll(req.Body)
		require.NoError(t, readErr)
		ClearAttachedSensitiveData(c)
		return string(out)
	}

	turn1 := runTurn(`{"messages":[{"role":"user","content":"` + historyText + `"},{"role":"user","content":"cc alpha@example.org and beta@example.org"}]}`)
	require.NotContains(t, turn1, "alpha@example.org")
	require.NotContains(t, turn1, "beta@example.org")

	// 审计记录应保留两个邮箱的引用（以换行分隔）。
	page, err := logs.ListGroupEntries(t.Context(), sensitive.BlockedLogListOptions{}, "conversation:conv-multi")
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)
	refs := strings.Split(page.Logs[0].MaskRef, "\n")
	require.Len(t, refs, 2)

	// 第二轮：同一历史段再次出现（无新增秘密，会写入 knownCleanMemo）。
	turn2 := runTurn(`{"messages":[{"role":"user","content":"` + historyText + `"},{"role":"user","content":"follow up question without secrets"}]}`)
	require.Contains(t, turn2, "s3cr3tVal99")

	// 第三轮：新消息以密码语境暴露了 s3cr3tVal99，snapshotID 失效，历史段中的同值也必须重新被掩码！
	turn3 := runTurn(`{"messages":[{"role":"user","content":"` + historyText + `"},{"role":"user","content":"password=s3cr3tVal99"}]}`)
	require.NotContains(t, turn3, "s3cr3tVal99")
}
