package logs

import (
	"bytes"
	"context"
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

	id, err := store.Record(context.Background(), sensitive.BlockedLog{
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
	req := httptest.NewRequest(http.MethodGet, "/blocked-logs/"+strconv.FormatInt(id, 10)+"/secrets", nil)
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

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
}

func TestAddBlockedLogAllowlist_IdempotentAndRejectsBareWildcard(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })

	router := gin.New()
	router.POST("/blocked-logs/allowlist", AddBlockedLogAllowlist(manager))

	post := func(entry string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]string{"entry": entry})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/blocked-logs/allowlist", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}

	// 首次新增。
	rec := post("sk-demo-*")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"added":true`)
	require.Contains(t, manager.GetSettings().ContentSafety.Allowlist.Entries, "sk-demo-*")

	// 重复新增应幂等返回 added=false。
	rec = post("sk-demo-*")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), `"added":false`)

	// 纯通配符必须被拒绝。
	rec = post("*")
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
