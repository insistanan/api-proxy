package logs

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/safety/sensitive"
)

func TestRevealBlockedLogSecrets_SupportsMaskAuditAndMultiRefs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	store, err := sensitive.NewBlockedStore(filepath.Join(dir, "blocked.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	mappings, err := sensitive.NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = mappings.Close() })

	maskRef := "MASKED_EMAIL_ABCDEFGHIJKLM_END"
	require.NoError(t, mappings.PutMapping("alice@example.org", "EMAIL", maskRef))
	auditRef, err := mappings.PutAuditSecret(context.Background(), "sk-live-secret-1234567890", "API_KEY")
	require.NoError(t, err)

	record, err := store.Record(context.Background(), sensitive.BlockedLog{
		APIType:       "messages",
		BlockType:     sensitive.BlockTypeCredential,
		RuleName:      "api_key",
		PromptSnippet: "mode=block source=user path=messages[0].content\n[凭据已隐藏:api_key]",
		MaskRef:       auditRef + "\n" + maskRef,
	})
	require.NoError(t, err)

	router := gin.New()
	router.GET("/blocked-logs/:id/secrets", RevealBlockedLogSecrets(store, mappings))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/blocked-logs/"+strconv.FormatInt(record.ID, 10)+"/secrets", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))

	var body struct {
		Secrets []struct {
			Placeholder string `json:"placeholder"`
			Found       bool   `json:"found"`
			Original    string `json:"original"`
			Kind        string `json:"kind"`
		} `json:"secrets"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Secrets, 2)
	require.Equal(t, auditRef, body.Secrets[0].Placeholder)
	require.True(t, body.Secrets[0].Found)
	require.Equal(t, "sk-live-secret-1234567890", body.Secrets[0].Original)
	require.Equal(t, "audit", body.Secrets[0].Kind)
	require.Equal(t, maskRef, body.Secrets[1].Placeholder)
	require.True(t, body.Secrets[1].Found)
	require.Equal(t, "alice@example.org", body.Secrets[1].Original)
	require.Equal(t, "mask", body.Secrets[1].Kind)

	// 删除一条记录不应影响另一条记录的共享引用，普通列表与详情不返回引用或原值。
	other, err := store.Record(t.Context(), sensitive.BlockedLog{
		APIType: "messages", BlockType: sensitive.BlockTypeCredential, RuleName: "api_key",
		ConfigMode: "mask", Stage: "response", ActualAction: "audited", MaskRefTruncated: true,
		MaskRef: auditRef + "\nAUDIT_MISSING_END", MaskRefKind: "audit",
	})
	require.NoError(t, err)
	deleted, err := store.Delete(t.Context(), record.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	router.GET("/blocked-logs", GetBlockedLogs(store, nil))
	router.GET("/blocked-logs/:id", GetBlockedLog(store))
	detail := "/blocked-logs/" + strconv.FormatInt(other.ID, 10)
	for _, path := range []string{"/blocked-logs", detail} {
		result := httptest.NewRecorder()
		router.ServeHTTP(result, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, result.Code)
		require.NotContains(t, result.Body.String(), auditRef)
		require.NotContains(t, result.Body.String(), body.Secrets[0].Original)
		require.Contains(t, result.Body.String(), `"actualAction":"audited"`)
		require.Contains(t, result.Body.String(), `"maskRefTruncated":true`)
	}
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, detail+"/secrets", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"maskRefTruncated":true`)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Secrets, 2)
	require.True(t, body.Secrets[0].Found)
	require.False(t, body.Secrets[1].Found)
}

func TestRevealBlockedLogSecrets_ExpiredRefsDoNotHideLiveValues(t *testing.T) {
	dir := t.TempDir()
	store, err := sensitive.NewBlockedStore(filepath.Join(dir, "blocked.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	path := filepath.Join(dir, "mappings.db")
	mappings, err := sensitive.NewMappingStore(path, filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mappings.Close()) })
	ctx := t.Context()
	const expiredMask = "MASKED_EMAIL_ABCDEFGHIJKLM_END"
	require.NoError(t, mappings.PutMapping("old@example.org", "EMAIL", expiredMask))
	expiredAudit, err := mappings.PutAuditSecret(ctx, "past@example.org", "EMAIL")
	require.NoError(t, err)
	live, err := mappings.PutAuditSecret(ctx, "current@example.org", "EMAIL")
	require.NoError(t, err)
	entry, err := store.Record(ctx, sensitive.BlockedLog{
		APIType: "messages", BlockType: sensitive.BlockTypeSensitiveInfo, MaskRef: expiredMask + "\n" + live + "\n" + expiredAudit,
	})
	require.NoError(t, err)
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	const old = "2000-01-01T00:00:00.000000000Z"
	_, err = db.ExecContext(ctx, `UPDATE redaction_mappings SET last_access = ? WHERE placeholder = ?`, old, expiredMask)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE audit_secret_refs SET last_access = ? WHERE ref = ?`, old, expiredAudit)
	require.NoError(t, err)
	router := gin.New()
	router.GET("/blocked-logs/:id/secrets", RevealBlockedLogSecrets(store, mappings))
	url := "/blocked-logs/" + strconv.FormatInt(entry.ID, 10) + "/secrets"
	for _, purge := range []bool{false, true} {
		if purge {
			require.NoError(t, mappings.Purge())
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, url, nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.JSONEq(t, `{"maskRefTruncated":false,"secrets":[
			{"placeholder":"`+expiredMask+`","kind":"mask","found":false},
			{"placeholder":"`+live+`","kind":"audit","found":true,"original":"current@example.org"},
			{"placeholder":"`+expiredAudit+`","kind":"audit","found":false}
		]}`, rec.Body.String())
	}
}

func TestRevealBlockedLogSecrets_DecryptionFailureDiscardsPartialResult(t *testing.T) {
	for _, kind := range []string{sensitive.MaskRefKindMask, sensitive.MaskRefKindAudit} {
		t.Run(kind, func(t *testing.T) { checkCorruptRevealRef(t, kind) })
	}
}

func checkCorruptRevealRef(t *testing.T, kind string) {
	t.Helper()
	dir := t.TempDir()
	store, err := sensitive.NewBlockedStore(filepath.Join(dir, "blocked.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	path := filepath.Join(dir, "mapping.db")
	mappings, err := sensitive.NewMappingStore(path, filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mappings.Close()) })
	ctx := t.Context()
	const mask = "MASKED_EMAIL_ABCDEFGHIJKLM_END"
	require.NoError(t, mappings.PutMapping("first@example.org", "EMAIL", mask))
	audit, err := mappings.PutAuditSecret(ctx, "second@example.org", "EMAIL")
	require.NoError(t, err)
	db, err := sql.Open("sqlite", path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	router := gin.New()
	router.GET("/blocked-logs/:id/secrets", RevealBlockedLogSecrets(store, mappings))
	// 第一项能正常解密，第二项密文损坏时不得交付已经读出的原值。
	refs, corrupt := mask+"\n"+audit, `UPDATE audit_secret_refs SET original_ct = x'00'`
	if kind == sensitive.MaskRefKindMask {
		refs, corrupt = audit+"\n"+mask, `UPDATE redaction_mappings SET original_ct = x'00'`
	}
	entry, err := store.Record(ctx, sensitive.BlockedLog{APIType: "messages", BlockType: sensitive.BlockTypeSensitiveInfo, MaskRef: refs})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, corrupt)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/blocked-logs/"+strconv.FormatInt(entry.ID, 10)+"/secrets", nil))
	require.Equal(t, http.StatusInternalServerError, rec.Code)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.JSONEq(t, `{"error":"读取脱敏映射失败"}`, rec.Body.String())
}

func TestRevealBlockedLogSecrets_LegacyLimitAfterDedup(t *testing.T) {
	dir := t.TempDir()
	store, err := sensitive.NewBlockedStore(filepath.Join(dir, "blocked.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	mappings, err := sensitive.NewMappingStore(filepath.Join(dir, "mappings.db"), filepath.Join(dir, "master-key"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, mappings.Close()) })
	router := gin.New()
	router.GET("/blocked-logs/:id/secrets", RevealBlockedLogSecrets(store, mappings))
	var raw string
	for count := 1; count <= 17; count++ {
		ref, err := mappings.PutAuditSecret(t.Context(), "sample-"+strconv.Itoa(count), "TOKEN")
		require.NoError(t, err)
		raw += ref + "\n\n " + ref + " \n"
		if count < 16 {
			continue
		}
		row, err := store.Record(t.Context(), sensitive.BlockedLog{
			APIType: "messages", BlockType: sensitive.BlockTypeCredential, MaskRef: raw,
		})
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/blocked-logs/"+strconv.FormatInt(row.ID, 10)+"/secrets", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		var result struct {
			Secrets []struct {
				Original string `json:"original"`
			} `json:"secrets"`
			Truncated bool `json:"maskRefTruncated"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
		require.Equal(t, count > 16, result.Truncated)
		require.Len(t, result.Secrets, 16)
		for i, item := range result.Secrets {
			require.Equal(t, "sample-"+strconv.Itoa(i+1), item.Original)
		}
	}
}

func TestAddBlockedLogAllowlist_IdempotentAndRejectsBareWildcard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })

	router := gin.New()
	router.POST("/blocked-logs/allowlist", AddBlockedLogAllowlist(manager))

	post := func(body map[string]any) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/blocked-logs/allowlist", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}

	settings := manager.GetSettings()
	settings.ContentSafety.Allowlist.Enabled = true
	require.NoError(t, manager.UpdateSettings(settings))
	// 首次新增（默认精确字面量模式）。
	rec := post(map[string]any{"entry": "sk-demo-*"})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"added":true`)
	require.Contains(t, rec.Body.String(), `"mode":"exact"`)
	require.Contains(t, manager.GetSettings().ContentSafety.Allowlist.Entries, "sk-demo-*")
	// 响应不回显原文，避免把放行原文写进接口响应体。
	require.NotContains(t, rec.Body.String(), `"sk-demo-*"`)

	// 重复新增应幂等返回 added=false 且标记 alreadyExists。
	rec = post(map[string]any{"entry": "sk-demo-*"})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"added":false`)
	require.Contains(t, rec.Body.String(), `"alreadyExists":true`)

	// 仅含星号在通配模式下必须被拒绝，防止一键放行任意文本。
	rec = post(map[string]any{"entry": "*", "mode": "wildcard"})
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// 显式通配模式写入 Patterns 而非 Entries。
	rec = post(map[string]any{"entry": "sk-demo-@example.com", "mode": "wildcard"})
	require.Equal(t, http.StatusBadRequest, rec.Code, "不含 '*' 的通配模式应被拒绝")
	rec = post(map[string]any{"entry": "sk-demo-*", "mode": "wildcard"})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, manager.GetSettings().ContentSafety.Allowlist.Patterns, "sk-demo-*")
}

func TestAddBlockedLogAllowlist_ConfirmsReenablingDisabledList(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })

	settings := manager.GetSettings()
	settings.ContentSafety.Allowlist.Enabled = false

	router := gin.New()
	router.POST("/blocked-logs/allowlist", AddBlockedLogAllowlist(manager))
	post := func(body map[string]any) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(body)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/blocked-logs/allowlist", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}

	// 空列表也应允许只保存，不隐式打开开关。
	settings.ContentSafety.Allowlist.Entries = []string{}
	require.NoError(t, manager.UpdateSettings(settings))
	rec := post(map[string]any{"entry": "new-value"})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), `"reenabledEntryCount":0`)
	require.False(t, manager.GetSettings().ContentSafety.Allowlist.Enabled)
	require.Empty(t, manager.GetSettings().ContentSafety.Allowlist.Entries)

	// 列表关闭且已有旧条目：不确认时返回确认信号，不落盘修改。
	settings.ContentSafety.Allowlist.Entries = []string{"old-a", "old-b"}
	require.NoError(t, manager.UpdateSettings(settings))
	rec = post(map[string]any{"entry": "new-value"})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "ALLOWLIST_ENABLE_CONFIRM")
	require.Contains(t, rec.Body.String(), `"reenabledEntryCount":2`)
	require.False(t, manager.GetSettings().ContentSafety.Allowlist.Enabled)

	var confirmation struct {
		Revision string `json:"contentSafetyRevision"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &confirmation))
	require.NotEmpty(t, confirmation.Revision)
	require.NotContains(t, rec.Body.String(), "old-a")

	// 数量相同也不能沿用旧确认，另一页可能已将精确值改成通配规则。
	settings.ContentSafety.Allowlist.Entries = []string{"old-a"}
	settings.ContentSafety.Allowlist.Patterns = []string{"example-*"}
	require.NoError(t, manager.UpdateSettings(settings))
	rec = post(map[string]any{"entry": "new-value", "confirmEnable": true, "expectedContentSafetyRevision": confirmation.Revision})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "CONFIG_CONFLICT")
	require.False(t, manager.GetSettings().ContentSafety.Allowlist.Enabled)
	require.NotContains(t, manager.GetSettings().ContentSafety.Allowlist.Entries, "new-value")

	// 仅保存条目、不开启列表。
	rec = post(map[string]any{"entry": "new-value", "saveOnly": true})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"added":true`)
	require.Contains(t, rec.Body.String(), `"allowlistEnabled":false`)
	require.Contains(t, rec.Body.String(), `"reenabledAllowlist":false`)
	require.False(t, manager.GetSettings().ContentSafety.Allowlist.Enabled)
	require.Contains(t, manager.GetSettings().ContentSafety.Allowlist.Entries, "new-value")

	// 显式确认后：开启列表并报告连带启用的旧条目数量。
	rec = post(map[string]any{"entry": "another-value", "confirmEnable": true})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.Contains(t, rec.Body.String(), "ALLOWLIST_ENABLE_CONFIRM")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &confirmation))
	rec = post(map[string]any{"entry": "another-value", "confirmEnable": true, "expectedContentSafetyRevision": confirmation.Revision})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"reenabledAllowlist":true`)
	require.Contains(t, rec.Body.String(), `"reenabledEntryCount":3`)
	require.True(t, manager.GetSettings().ContentSafety.Allowlist.Enabled)

	// 选择只保存时，若列表已被其他操作开启，不能把新值直接加入生效列表。
	rec = post(map[string]any{"entry": "draft-only", "saveOnly": true, "expectedContentSafetyRevision": confirmation.Revision})
	require.Equal(t, http.StatusConflict, rec.Code)
	require.NotContains(t, manager.GetSettings().ContentSafety.Allowlist.Entries, "draft-only")
}

func TestGetBlockedLogs_AcceptsImagesAndRejectsUnsupportedAPIType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := sensitive.NewBlockedStore(filepath.Join(t.TempDir(), "blocked.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	_, err = store.Record(context.Background(), sensitive.BlockedLog{
		APIType:        "images",
		BlockType:      sensitive.BlockTypeSensitiveInfo,
		RuleName:       "email",
		PromptSnippet:  "mode=block source=user path=prompt\n[敏感信息已隐藏:email]",
		RequestID:      "req-img-query",
		ConversationID: "conv-img-query",
	})
	require.NoError(t, err)

	router := gin.New()
	router.GET("/blocked-logs", GetBlockedLogs(store, nil))

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/blocked-logs?apiType=images", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var listResp sensitive.BlockedLogPage
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &listResp))
	require.EqualValues(t, 1, listResp.Total)
	require.Len(t, listResp.Logs, 1)
	require.Equal(t, "images", listResp.Logs[0].APIType)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/blocked-logs?apiType=embeddings", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestParseMaskRefs_DeduplicatesAndPreservesOrder(t *testing.T) {
	refs, truncated := parseMaskRefs("  \n \t ")
	require.Empty(t, refs)
	require.False(t, truncated)
	refs, truncated = parseMaskRefs(" AUDIT_KEY_1 \n\nMASKED_PHONE_1\nAUDIT_KEY_1\n")
	require.Equal(t, []string{"AUDIT_KEY_1", "MASKED_PHONE_1"}, refs)
	require.False(t, truncated)
}
