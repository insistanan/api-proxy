package pipeline

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func enableNamedSecrets(s *config.ContentSafetyConfig) {
	s.Credential.Enabled = true
	s.Credential.EnabledRules = []string{config.CredentialRuleNamedSecret}
}

const responseTestValue = "sampleValue83QZ"

func inspectCredentialResponse(t *testing.T, c *RequestBinding, stream bool) (string, error) {
	t.Helper()
	if !stream {
		const body = `{"content":[{"type":"tool_use","name":"lookup","input":{"password":"` + responseTestValue + `"}}]}`
		checked, err := RunAttachedPostResponseHooks(t.Context(), c, []byte(body))
		return string(checked), err
	}
	const key = "messages.content_block.0"
	const delta = `data: {"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"password\":\"` + responseTestValue + `\"}"}}` + "\n\n"
	const stop = `data: {"type":"content_block_stop","index":0}` + "\n\n"
	pending, err := InspectAttachedSSEEvent(c, delta, func(_ int, event map[string]any) error {
		fragment := event["delta"].(map[string]any)["partial_json"].(string)
		return FeedAttachedStreamToolArgumentsForKey(c, key, fragment, "lookup")
	})
	require.Empty(t, pending)
	if err != nil {
		return pending, err
	}
	return RestoreAttachedSSEEvent(c, stop)
}

func TestResponseCredential_DispositionAndDelivery(t *testing.T) {
	const secret = responseTestValue
	for _, mode := range []string{config.ContentSafetyModeBlock, config.ContentSafetyModeMask} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", mode, stream), func(t *testing.T) {
				p, store, mappings := setupAuditPipeline(t, mode, enableNamedSecrets)
				c := &RequestBinding{Ctx: t.Context()}
				AttachHookPipeline(c, p, HookContext{APIType: "messages", Stream: stream, ConversationID: "conv", RedactionScope: "scope"})
				defer ClearAttachedSensitiveData(c)
				delivered, err := inspectCredentialResponse(t, c, stream)
				if !stream && err == nil {
					// 同请求重复扫描不重复记账。
					_, err = inspectCredentialResponse(t, c, false)
				}
				action := sensitive.BlockedLogActionAudited
				if mode == config.ContentSafetyModeBlock {
					require.NotNil(t, ContentSafetyErrorFrom(err))
					require.NotContains(t, err.Error(), secret)
					require.Empty(t, delivered)
					action = sensitive.BlockedLogActionBlocked
				} else {
					require.NoError(t, err)
					require.Contains(t, delivered, secret)
				}
				page, err := store.List(t.Context(), sensitive.BlockedLogListOptions{})
				require.NoError(t, err)
				require.Len(t, page.Logs, 1)
				row := page.Logs[0]
				require.EqualValues(t, 1, row.HitCount)
				require.Equal(t, mode, row.ConfigMode)
				require.Equal(t, sensitive.BlockedLogStageResponse, row.Stage)
				require.Equal(t, action, row.ActualAction)
				require.Equal(t, sensitive.MaskRefKindAudit, row.MaskRefKind)
				require.NotContains(t, row.PromptSnippet, secret)
				lookup, err := mappings.LookupRevealRef(row.MaskRef)
				require.NoError(t, err)
				require.Equal(t, secret, lookup.Original)
			})
		}
	}
}

func TestResponseCredential_AuditFailureStopsDelivery(t *testing.T) {
	for _, mode := range []string{config.ContentSafetyModeBlock, config.ContentSafetyModeMask} {
		for _, stream := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stream=%t", mode, stream), func(t *testing.T) {
				p, store, mappings := setupAuditPipeline(t, mode, enableNamedSecrets)
				c := &RequestBinding{Ctx: t.Context()}
				AttachHookPipeline(c, p, HookContext{APIType: "messages", Stream: stream, RedactionScope: "scope"})
				defer ClearAttachedSensitiveData(c)
				// 在请求快照就绪后再关闭映射库，单独触发独立审计引用写入失败。
				require.NoError(t, mappings.Close())
				out, err := inspectCredentialResponse(t, c, stream)
				require.ErrorIs(t, err, sensitive.ErrMappingStoreClosed)
				require.Empty(t, out)
				require.NotContains(t, err.Error(), responseTestValue)
				page, listErr := store.List(t.Context(), sensitive.BlockedLogListOptions{})
				require.NoError(t, listErr)
				if mode == config.ContentSafetyModeMask {
					require.NotNil(t, ContentSafetyHookErrorFrom(err))
					require.Empty(t, page.Logs)
					return
				}
				require.NotNil(t, ContentSafetyErrorFrom(err))
				require.Len(t, page.Logs, 1)
				row := page.Logs[0]
				require.Equal(t, sensitive.BlockedLogActionBlocked, row.ActualAction)
				require.False(t, row.CanReveal)
				require.Empty(t, row.MaskRef)
				require.NotContains(t, row.PromptSnippet, responseTestValue)
			})
		}
	}
}

func TestRequestAudit_AdjacentRulesKeepSeparateReferences(t *testing.T) {
	const email = "person@example.org"
	const password = "value84299"
	const prompt = `{"prompt":"联系 ` + email + ` password=` + password + ` 结束"}`
	for _, mode := range []string{config.ContentSafetyModeMask, config.ContentSafetyModeBlock} {
		t.Run(mode, func(t *testing.T) {
			p, store, mappings := setupAuditPipeline(t, mode, enableNamedSecrets)
			c := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(c, p, HookContext{APIType: "images", RedactionScope: "scope"})
			defer ClearAttachedSensitiveData(c)
			req := httptest.NewRequest("POST", "/", strings.NewReader(prompt))
			req.Header.Set("Content-Type", "application/json")
			err := RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "images")
			want := map[string]string{sensitive.BlockTypeCredential: password}
			action, kind := sensitive.BlockedLogActionBlocked, sensitive.MaskRefKindAudit
			if mode == config.ContentSafetyModeMask {
				require.NoError(t, err)
				out, ok := PreparedRequestBody(req)
				require.True(t, ok)
				require.NotContains(t, string(out), email)
				require.NotContains(t, string(out), password)
				restored, err := RestoreAttachedResponseBody(c, out)
				require.NoError(t, err)
				require.JSONEq(t, prompt, string(restored))
				want[sensitive.BlockTypeSensitiveInfo] = email
				action, kind = sensitive.BlockedLogActionMasked, sensitive.MaskRefKindMask
			} else {
				// 凭据检测先阻断，即使相邻邮箱尚未扫描也不能在摘要中出现。
				require.NotNil(t, ContentSafetyErrorFrom(err))
				require.NotContains(t, err.Error(), email)
				require.NotContains(t, err.Error(), password)
			}
			page, err := store.List(t.Context(), sensitive.BlockedLogListOptions{})
			require.NoError(t, err)
			require.Len(t, page.Logs, len(want))
			for _, row := range page.Logs {
				require.Equal(t, action, row.ActualAction)
				require.Equal(t, kind, row.MaskRefKind)
				require.NotContains(t, row.PromptSnippet, email)
				require.NotContains(t, row.PromptSnippet, password)
				lookup, err := mappings.LookupRevealRef(row.MaskRef)
				require.NoError(t, err)
				require.True(t, lookup.Found)
				require.Equal(t, want[row.BlockType], lookup.Original)
				delete(want, row.BlockType)
			}
			require.Empty(t, want)
		})
	}
}

func TestRequestAudit_LiteralKeysStayDistinctFromNestedPaths(t *testing.T) {
	p, store, _ := setupAuditPipeline(t, config.ContentSafetyModeMask, nil)
	const value = "sample@example.org"
	const input = `{"a.b":"` + value + `","a":{"b":"` + value + `"},"items[0]":"` + value + `","items":["` + value + `"]}`
	const body = `{"messages":[{"role":"assistant","content":[{"type":"tool_use","name":"lookup","input":` + input + `}]}]}`
	for i := 1; i <= 2; i++ {
		c := &RequestBinding{Ctx: t.Context()}
		AttachHookPipeline(c, p, HookContext{
			APIType: "messages", RequestID: fmt.Sprintf("request-%d", i), ConversationID: "conv-paths", RedactionScope: "scope-paths",
		})
		t.Cleanup(func() { ClearAttachedSensitiveData(c) })
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		require.NoError(t, RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "messages"))
		prepared, ok := PreparedRequestBody(req)
		require.True(t, ok)
		require.NotContains(t, string(prepared), value)
		require.Equal(t, 4, strings.Count(string(prepared), "MASKED_EMAIL_"))
		page, err := store.List(t.Context(), sensitive.BlockedLogListOptions{})
		require.NoError(t, err)
		require.Len(t, page.Logs, 4)
		for _, row := range page.Logs {
			require.EqualValues(t, i, row.HitCount)
			require.Equal(t, sensitive.BlockedLogActionMasked, row.ActualAction)
			require.Contains(t, row.PromptSnippet, "path=[字段已隐藏]")
			require.JSONEq(t, strings.ReplaceAll(body, value, row.MaskRef), string(prepared))
		}
	}
}

func TestAudit_AllowedToolHidesDynamicKeysAndValues(t *testing.T) {
	const value = "allowed@example.org"
	// 自定义键即使看起来像协议字段和数组下标，也不能公开。
	const tool = `{"type":"tool_use","name":"lookup","input":{"text[1234]":"` + value + `","other":"` + value + `"}}`
	p, store, _ := setupAuditPipeline(t, config.ContentSafetyModeBlock, func(s *config.ContentSafetyConfig) {
		enableNamedSecrets(s)
		s.Whitelist.Enabled = true
		s.Whitelist.ToolNames = []string{"lookup"}
		s.Allowlist.Enabled = true
		s.Allowlist.Entries = []string{value}
	})
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, p, HookContext{APIType: "messages"})
	defer ClearAttachedSensitiveData(c)
	const request = `{"messages":[{"role":"assistant","content":[` + tool + `]}]}`
	req := httptest.NewRequest("POST", "/", strings.NewReader(request))
	req.Header.Set("Content-Type", "application/json")
	require.NoError(t, RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "messages"))
	prepared, ok := PreparedRequestBody(req)
	require.True(t, ok)
	require.Equal(t, request, string(prepared))
	const response = `{"content":[` + tool + `]}`
	out, err := RunAttachedPostResponseHooks(t.Context(), c, []byte(response))
	require.NoError(t, err)
	require.Equal(t, response, string(out))
	page, err := store.List(t.Context(), sensitive.BlockedLogListOptions{})
	require.NoError(t, err)
	stages := make(map[string]int)
	for _, row := range page.Logs {
		stages[row.Stage]++
		require.Equal(t, sensitive.BlockTypeWhitelist, row.BlockType)
		require.Equal(t, "lookup", row.RuleName)
		require.Equal(t, sensitive.BlockedLogActionAllowed, row.ActualAction)
		require.Contains(t, row.PromptSnippet, "[字段已隐藏]")
		require.NotContains(t, row.PromptSnippet, "text[1234]")
		require.NotContains(t, row.PromptSnippet, value)
		require.False(t, row.CanReveal)
	}
	// 两个键和两个相同的值分别记录，值同时命中精确放行时仍以工具白名单为准。
	require.Equal(t, map[string]int{sensitive.BlockedLogStageRequest: 4, sensitive.BlockedLogStageResponse: 4}, stages)
}

func TestResponseAudit_StreamToolIDOnlyDistinguishesEvents(t *testing.T) {
	p, logs, _ := setupAuditPipeline(t, config.ContentSafetyModeMask, enableNamedSecrets)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, p, HookContext{APIType: "responses", Stream: true, ConversationID: "conv-tools"})
	defer ClearAttachedSensitiveData(c)
	const args = `{"password":"` + responseTestValue + `"}`
	for _, key := range []string{"private-id-a", "private-id-b"} {
		for range 2 {
			require.NoError(t, FeedAttachedStreamToolArgumentsSnapshot(c, key, args, "lookup"))
		}
	}
	page, err := logs.List(t.Context(), sensitive.BlockedLogListOptions{})
	require.NoError(t, err)
	require.Len(t, page.Logs, 2)
	for _, row := range page.Logs {
		require.EqualValues(t, 1, row.HitCount)
		require.Equal(t, sensitive.BlockedLogActionAudited, row.ActualAction)
		require.Contains(t, row.PromptSnippet, "path=[字段已隐藏]")
		require.NotContains(t, row.PromptSnippet, "private-id-")
		require.NotContains(t, row.PromptSnippet, responseTestValue)
	}
}

func TestRequestAudit_DeferredMaskBeforeSignedBlock(t *testing.T) {
	p, store, _ := setupImagesAuditPipeline(t, config.ContentSafetyModeMask)
	c := &RequestBinding{Ctx: t.Context()}
	AttachHookPipeline(c, p, HookContext{APIType: "responses", RedactionScope: "scope"})
	defer ClearAttachedSensitiveData(c)
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"input":[{"type":"input_text","text":"first@example.org"},{"type":"compaction","content":"signed@example.org"}]}`))
	req.Header.Set("Content-Type", "application/json")
	err := RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "responses")
	require.NotNil(t, ContentSafetyErrorFrom(err))
	require.NotContains(t, err.Error(), "@example.org")
	page, err := store.List(t.Context(), sensitive.BlockedLogListOptions{})
	require.NoError(t, err)
	require.Len(t, page.Logs, 2)
	byAction := make(map[string]sensitive.BlockedLog)
	for _, row := range page.Logs {
		require.Equal(t, sensitive.BlockedLogStageRequest, row.Stage)
		require.Equal(t, config.ContentSafetyModeMask, row.ConfigMode)
		require.NotContains(t, row.PromptSnippet, "@example.org")
		byAction[row.ActualAction] = row
	}
	require.Contains(t, byAction, sensitive.BlockedLogActionUnmodified)
	require.False(t, byAction[sensitive.BlockedLogActionUnmodified].CanReveal)
	require.Equal(t, sensitive.MaskRefKindAudit, byAction[sensitive.BlockedLogActionBlocked].MaskRefKind)
}

func TestRequestAudit_ReferenceLimitDoesNotLimitHiding(t *testing.T) {
	for _, mode := range []string{config.ContentSafetyModeBlock, config.ContentSafetyModeMask} {
		p, store, mappings := setupImagesAuditPipeline(t, mode)
		for _, count := range []int{16, 17} {
			c := &RequestBinding{Ctx: t.Context()}
			AttachHookPipeline(c, p, HookContext{APIType: "images", ConversationID: fmt.Sprint(count), RedactionScope: "scope"})
			defer ClearAttachedSensitiveData(c)
			var values []string
			for i := range count {
				values = append(values, fmt.Sprintf("person%d@example.org", i))
			}
			text := "联系 " + strings.Join(values, " ") + " " + values[0] + " password=anotherSample45"
			req := httptest.NewRequest("POST", "/", strings.NewReader(`{"prompt":"`+text+`"}`))
			req.Header.Set("Content-Type", "application/json")
			err := RunAttachedPreRequestHooks(t.Context(), c, req, "primary", "images")
			if mode == config.ContentSafetyModeBlock {
				require.NotNil(t, ContentSafetyErrorFrom(err))
			} else {
				require.NoError(t, err)
			}
			if mode == config.ContentSafetyModeMask {
				out, ok := PreparedRequestBody(req)
				require.True(t, ok)
				require.NotContains(t, string(out), "@example.org")
				require.Equal(t, count+1, strings.Count(string(out), "MASKED_EMAIL_"))
			}
			page, err := store.ListGroupEntries(t.Context(), sensitive.BlockedLogListOptions{}, "conversation:"+fmt.Sprint(count))
			require.NoError(t, err)
			require.Len(t, page.Logs, 1)
			row := page.Logs[0]
			require.Equal(t, count > 16, row.MaskRefTruncated)
			refs := strings.Split(row.MaskRef, "\n")
			require.Len(t, refs, 16)
			for i, ref := range refs {
				lookup, err := mappings.LookupRevealRef(ref)
				require.NoError(t, err)
				require.Equal(t, values[i], lookup.Original)
			}
			raw, err := json.Marshal(page)
			require.NoError(t, err)
			for _, hidden := range []string{"@example.org", "anotherSample45", refs[0]} {
				require.NotContains(t, string(raw), hidden)
			}
		}
	}
}
