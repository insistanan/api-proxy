package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/management/promptlibrary"
)

func promptLibraryRouter(a *app) *gin.Engine {
	router := gin.New()
	group := router.Group("/api", middleware.AdminAuthMiddleware(&config.EnvConfig{ProxyAccessKey: "test-admin"}))
	a.setupExtensionsGitAPI(group)
	return router
}

func TestPromptLibraryRoutes_AdminBoundaryAndContract(t *testing.T) {
	a := &app{}
	a.initPromptLibrary(filepath.Join(t.TempDir(), "library.db"))
	require.NotNil(t, a.promptLibrary)
	t.Cleanup(func() { require.NoError(t, a.shutdown()) })
	router := promptLibraryRouter(a)
	routes := map[string]bool{}
	for _, route := range router.Routes() {
		if !strings.HasPrefix(route.Path, "/api/prompt-library") {
			continue
		}
		routes[route.Method+" "+route.Path] = true
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(route.Method, route.Path, nil))
		require.Equal(t, 401, rec.Code, route.Path)
	}
	for _, route := range []string{"GET /api/prompt-library", "POST /api/prompt-library", "PUT /api/prompt-library/:id", "DELETE /api/prompt-library/:id", "POST /api/prompt-library/import"} {
		require.True(t, routes[route], route)
	}
	rec := channelAdminRequest(t, router, "GET", "/api/prompt-library", "", 200)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.JSONEq(t, `[]`, rec.Body.String())
	rec = channelAdminRequest(t, router, "POST", "/api/prompt-library", `{"title":"审查","content":"代码","tags":["Go"]}`, 201)
	var entry promptlibrary.Entry
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &entry))
	channelAdminRequest(t, router, "PUT", "/api/prompt-library/"+entry.ID, `{"title":"审查","content":"修改","updatedAt":1}`, 409)
	channelAdminRequest(t, router, "POST", "/api/prompt-library/import", `{"prompts":[{"title":"导入","content":"内容","tags":["标签"]}]}`, 200)
	channelAdminRequest(t, router, "DELETE", "/api/prompt-library/"+entry.ID+"?updatedAt="+strconv.FormatInt(entry.UpdatedAt, 10), "", 204)
	entries, err := a.promptLibrary.List(context.Background())
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, "导入", entries[0].Title)
}

func TestPromptLibraryInit_FailureDegradesToUnavailable(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(blocker, []byte("block"), 0600))
	a := &app{}
	a.initPromptLibrary(filepath.Join(blocker, "library.db"))
	require.Nil(t, a.promptLibrary)
	require.Empty(t, a.cleanups)
	router := promptLibraryRouter(a)
	channelAdminRequest(t, router, "GET", "/api/prompt-library", "", 503)
}
