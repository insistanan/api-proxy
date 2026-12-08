package promptlibrary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/management/promptlibrary"
)

func TestAPI_StatusAndImport(t *testing.T) {
	store, err := promptlibrary.Open(context.Background(), filepath.Join(t.TempDir(), "library.db"))
	require.NoError(t, err)
	defer func() { require.NoError(t, store.Close()) }()
	router := gin.New()
	Register(router.Group("/api"), store)
	request := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/prompt-library"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, status, rec.Code, rec.Body.String())
		return rec
	}
	require.Equal(t, "no-store", request("GET", "", "", 200).Header().Get("Cache-Control"))
	request("POST", "", `{`, 400)
	request("POST", "", `{"title":"无正文"}`, 400)
	rec := request("POST", "", `{"title":"标题","content":"正文","tags":["标签"]}`, 201)
	var entry promptlibrary.Entry
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &entry))
	request("PUT", "/"+entry.ID, `{"title":"标题","content":"修改","updatedAt":1}`, 409)
	request("DELETE", "/missing?updatedAt=1", "", 404)
	request("DELETE", "/"+entry.ID, `{"updatedAt":1}`, 400)
	request("DELETE", "/"+entry.ID+"?updatedAt=invalid", "", 400)
	request("DELETE", "/"+entry.ID+"?updatedAt=0", "", 400)
	request("DELETE", "/"+entry.ID+"?updatedAt=1", "", 409)
	request("PUT", "/missing", `{"title":"标题","content":"修改","updatedAt":1}`, 404)
	request("POST", "/import", `{"prompts":[{"title":"置顶","content":"正文","pinned":true}]}`, 400)
	request("POST", "/import", `{"prompts":[{"title":"新的","content":"正文"},{"title":"无正文"}]}`, 400)
	rec = request("POST", "/import", `{"prompts":[{"title":"标题","content":"正文"},{"title":"新的","content":"正文","tags":["导入"]}]}`, 200)
	var result promptlibrary.ImportResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
	require.Equal(t, 1, result.Added)
	require.Equal(t, 1, result.Skipped)
	request("DELETE", "/"+entry.ID+"?updatedAt="+strconv.FormatInt(entry.UpdatedAt, 10), "", 204)
}

func TestAPI_Unavailable(t *testing.T) {
	router := gin.New()
	Register(router.Group("/api"), nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("GET", "/api/prompt-library", nil))
	require.Equal(t, 503, rec.Code)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
}

func TestAPI_InternalErrorIsLoggedAndRedacted(t *testing.T) {
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(original) })
	rec := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(rec)
	respondError(ctx, errors.New("sqlite /private/library.db SELECT private_content"))
	require.Equal(t, 500, rec.Code)
	require.JSONEq(t, `{"error":"提示词库操作失败，请查看网关运行日志"}`, rec.Body.String())
	require.Contains(t, output.String(), "[PromptLibrary-API]")
	require.Contains(t, output.String(), "/private/library.db")
}
