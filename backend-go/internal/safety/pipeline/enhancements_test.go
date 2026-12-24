package pipeline

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func TestWildcardAllowlist_AnchorsAndNonOverlappingParts(t *testing.T) {
	for _, tc := range []struct {
		pattern, value string
		want           bool
	}{
		{"ab*bc", "abc", false},
		{"ab*bc", "abbc", true},
		{"*aba*aba", "ababa", false},
		{"*aba*aba", "abaaba", true},
		{"ab**cd***ef", "ab/cd\nef", true},
		{"ab**cd***ef", "abef", false},
		{"前*中*后", "前中间中后", true},
		{"前*中*后", "在前中后", false},
		{"前*中*后", "前中后面", false},
		{"*xy*", "xy", true},
		{"*xy*", "", false},
		{"literal", "literal-more", false},
	} {
		require.Equal(t, tc.want, matchAllowlistWildcard(tc.pattern, tc.value), "%q 与 %q", tc.pattern, tc.value)
	}
}

func TestWildcardAllowlist_MatchesAndValidates(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.Allowlist.Enabled = true
	settings.Allowlist.Patterns = []string{"sk-demo-*", "*@example.com", "10.0.*"}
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
		bad.Allowlist.Patterns = []string{invalid}
		require.Error(t, config.ValidateContentSafetyConfig(bad), "条目 %q 应被拒绝", invalid)
	}
}

// TestAllowlistExactAndWildcardSemantics 锁定 S04 的语义边界：
// 精确条目即使包含 '*' 也按字面值匹配；通配模式只过滤具体命中区间，不做整段放行。
func TestAllowlistExactAndWildcardSemantics(t *testing.T) {
	settings := config.DefaultContentSafetyConfig()
	settings.Enabled = true
	settings.Allowlist.Enabled = true
	settings.Allowlist.Entries = []string{"sk-literal-*", "127.0.0.1"}
	settings.Allowlist.Patterns = []string{"sk-demo-*"}
	require.NoError(t, config.ValidateContentSafetyConfig(settings))

	index := buildAllowlistIndex(settings)
	// 旧条目中的 '*' 按字面值匹配，不再隐式变成通配规则。
	require.True(t, index.allowsExact("sk-literal-*"))
	require.False(t, index.allows("sk-literal-abcdef"))
	// 显式通配模式生效；精确条目优先。
	require.True(t, index.allows("sk-demo-abcdef"))
	require.Equal(t, allowlistMatchExact, index.matchValue("sk-literal-*"))

	// 工具白名单优先于整段精确放行。
	settings.Whitelist.Enabled = true
	settings.Whitelist.ToolNames = []string{"Bash"}
	index = buildAllowlistIndex(settings)
	toolSegment := &SafetySegment{Source: safetySourceToolResult, ToolName: "Bash", Text: "127.0.0.1"}
	require.True(t, index.allowsTool(toolSegment))
	require.True(t, index.allowsExact("127.0.0.1"))
}

func TestAllowlist_KnownValuesRequireWholeSegmentExemption(t *testing.T) {
	const exact = "first@example.org"
	const wildcard = "second@example.org"
	const other = "other@example.net"
	p, logs, mappings := setupAuditPipeline(t, config.ContentSafetyModeMask, func(s *config.ContentSafetyConfig) {
		s.Allowlist = config.AllowlistConfig{Enabled: true, Entries: []string{exact}, Patterns: []string{"second@*"}}
	})
	seed := mappings.NewScopedVault(t.Context(), "known", nil)
	require.NoError(t, seed.Err())
	firstRef := maskTestValue(t, seed, "EMAIL", exact)
	secondRef := maskTestValue(t, seed, "EMAIL", wildcard)
	require.NoError(t, seed.CommitScope())
	seed.Clear()

	for _, scope := range []string{"known", "independent"} {
		t.Run(scope, func(t *testing.T) {
			c := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(c, p, HookContext{APIType: "images", RedactionScope: scope, ConversationID: scope})
			defer ClearAttachedSensitiveData(c)
			// 最后一段整体也匹配 second@*，仍要处理另一个未放行的邮箱。
			const body = `{"prompt":["` + exact + `","` + wildcard + `","cc ` + exact + `","` + wildcard + ` and ` + other + `"]}`
			req := httptest.NewRequest("POST", "/", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			require.NoError(t, RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "images"))
			out, ok := PreparedRequestBody(req)
			require.True(t, ok)
			var payload struct{ Prompt []string }
			require.NoError(t, json.Unmarshal(out, &payload))
			require.Len(t, payload.Prompt, 4)
			require.Equal(t, exact, payload.Prompt[0])
			first, second := exact, wildcard
			if scope == "known" {
				first, second = firstRef, secondRef
			}
			require.Equal(t, second, payload.Prompt[1])
			require.Equal(t, "cc "+first, payload.Prompt[2])
			require.True(t, strings.HasPrefix(payload.Prompt[3], second+" and MASKED_EMAIL_"))
			require.NotContains(t, string(out), other)
			restored, err := RestoreAttachedResponseBody(c, out)
			require.NoError(t, err)
			require.JSONEq(t, body, string(restored))
			page, err := logs.ListGroupEntries(t.Context(), sensitive.BlockedLogListOptions{}, "conversation:"+scope)
			require.NoError(t, err)
			allowed := 0
			for _, row := range page.Logs {
				if row.ActualAction == sensitive.BlockedLogActionAllowed {
					require.Equal(t, "allowlist_exact", row.RuleName)
					require.Contains(t, row.PromptSnippet, "path=prompt[0]")
					allowed++
				}
			}
			require.Equal(t, 1, allowed)
		})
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
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))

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
	require.NoError(t, manager.PatchSettings(config.SettingsPatch{ContentSafety: &settings.ContentSafety}))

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

func bindHistoryRequest(t *testing.T, p *Pipeline, scope string) *RequestBinding {
	t.Helper()
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, p, HookContext{APIType: "messages", ConversationID: scope, RedactionScope: scope})
	t.Cleanup(func() { ClearAttachedSensitiveData(c) })
	return c
}

func TestKnownCleanMemo_EmbeddedIdentifierExpansionInvalidatesSnapshot(t *testing.T) {
	warmPipeline, logs, mappings := setupAuditPipeline(t, config.ContentSafetyModeMask, func(s *config.ContentSafetyConfig) {
		s.Credential.Enabled = true
		s.Credential.EnabledRules = []string{config.CredentialRuleAPIKey}
	})
	coldPipeline := NewContentSafetyPipelineWithMappingStore(warmPipeline.preRequest.cfgManager, logs, nil, mappings)
	run := func(c *RequestBinding, body string) string {
		t.Helper()
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		require.NoError(t, RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "messages"))
		out, ok := PreparedRequestBody(req)
		require.True(t, ok)
		return string(out)
	}

	// 长原值嵌入标识符后不再命中独立凭据规则，由已知值复查扩展保护范围。
	const secret = "sk-ant-api03-abcdefghijklmnopqrstuvwx"
	const embedded = "acct_" + secret + "_end"
	const scope = "conv-embed"
	seed := run(bindHistoryRequest(t, warmPipeline, scope), `{"messages":[{"role":"user","content":"key `+secret+`"}]}`)
	require.NotContains(t, seed, secret)
	cleanHistory := strings.Repeat("ordinary engineering discussion without secrets ", 3)
	run(bindHistoryRequest(t, warmPipeline, scope), `{"messages":[{"role":"user","content":"`+cleanHistory+`"}]}`)

	// 先绑定同一份授权快照，避免第二组提前看见第一组提交的完整标识符映射。
	warm := bindHistoryRequest(t, warmPipeline, scope)
	cold := bindHistoryRequest(t, coldPipeline, scope)
	warmHook, err := attachedPipelineFromContext(warm)
	require.NoError(t, err)
	coldHook, err := attachedPipelineFromContext(cold)
	require.NoError(t, err)
	id := warmHook.vault.KnownSnapshotID()
	require.NotZero(t, id)
	require.Equal(t, id, coldHook.vault.KnownSnapshotID())
	require.True(t, warmHook.preRequestSnapshot.knownClean.isClean(id, cleanHistory, &segmentDigest{}))
	require.Empty(t, warmHook.vault.AuditPlaceholder(embedded))

	fresh := cleanHistory + "new text"
	payload := `{"messages":[` +
		`{"role":"user","content":"account ` + embedded + ` logged in"},` +
		`{"role":"user","content":"` + cleanHistory + `"},` +
		`{"role":"user","content":"` + fresh + `"},` +
		`{"role":"user","content":"audit ` + embedded + ` again"}` +
		`]}`
	outWarm := run(warm, payload)
	outCold := run(cold, payload)
	require.Equal(t, outCold, outWarm)
	require.NotContains(t, outWarm, secret)
	for _, hook := range []*attachedHookPipeline{warmHook, coldHook} {
		require.Zero(t, hook.vault.KnownSnapshotID())
		require.NotEmpty(t, hook.vault.AuditPlaceholder(embedded))
		require.False(t, hook.preRequestSnapshot.knownClean.isClean(id, fresh, &segmentDigest{}), "映射扩展后不能向旧快照写入洁净摘要")
	}
	require.False(t, coldHook.preRequestSnapshot.knownClean.isClean(id, cleanHistory, &segmentDigest{}))
	otherOut := run(bindHistoryRequest(t, warmPipeline, "conv-other"), `{"messages":[{"role":"user","content":"account `+embedded+` logged in"}]}`)
	require.Contains(t, otherOut, embedded)
}

func TestKnownCleanMemo_NewGrantRechecksSignedHistory(t *testing.T) {
	const scope = "signed-history"
	const value = "historyValue82"
	const history = "A previously ordinary field from the project notes contains " + value
	const signed = `{"role":"assistant","content":[{"type":"thinking","thinking":"` + history + `","signature":"fixture"}]}`
	const clean = `{"role":"user","content":"Ordinary follow-up question about the project layout."}`
	const body = `{"messages":[` + clean + `,` + signed + `]}`
	warm, logs, store := setupAuditPipeline(t, config.ContentSafetyModeMask, enableNamedSecrets)
	cold := NewContentSafetyPipelineWithMappingStore(warm.preRequest.cfgManager, logs, nil, store)
	grant := func(original string) string {
		t.Helper()
		v := store.NewScopedVault(t.Context(), scope, nil)
		defer v.Clear()
		ref := maskTestValue(t, v, "CUSTOM", original)
		require.NoError(t, v.CommitScope())
		return ref
	}
	check := func(c *RequestBinding, payload string) error {
		t.Helper()
		req := httptest.NewRequest("POST", "/", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		err := RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "messages")
		out, ok := PreparedRequestBody(req)
		require.Equal(t, err == nil, ok)
		if err == nil {
			require.Equal(t, payload, string(out))
		}
		return err
	}
	grant("unrelatedValue15")
	initial := bindHistoryRequest(t, warm, scope)
	require.NoError(t, check(initial, body))
	attached, err := attachedPipelineFromContext(initial)
	require.NoError(t, err)
	id := attached.vault.KnownSnapshotID()
	require.NotZero(t, id)
	require.True(t, attached.preRequestSnapshot.knownClean.isClean(id, history, &segmentDigest{}))

	// 已绑定的请求固定旧授权。新请求必须按新授权重新判断同一份签名正文。
	active := bindHistoryRequest(t, warm, scope)
	ref := grant(value)
	require.NoError(t, check(active, body))
	for _, payload := range []string{body, `{"messages":[` + signed + `,` + clean + `]}`} {
		for _, p := range []*Pipeline{warm, cold} {
			c := bindHistoryRequest(t, p, scope)
			blocked := ContentSafetyErrorFrom(check(c, payload))
			require.NotNil(t, blocked)
			require.Equal(t, "known_sensitive_immutable", blocked.RuleName)
			require.Equal(t, ref, blocked.MaskRef)
			require.NotContains(t, blocked.Snippet, value)
		}
	}
	page, err := logs.ListGroupEntries(t.Context(), sensitive.BlockedLogListOptions{}, "conversation:"+scope)
	require.NoError(t, err)
	require.Len(t, page.Logs, 4)
	for _, entry := range page.Logs {
		require.Equal(t, sensitive.BlockedLogActionBlocked, entry.ActualAction)
		require.Equal(t, sensitive.MaskRefKindMask, entry.MaskRefKind)
		require.Equal(t, ref, entry.MaskRef)
	}
}
