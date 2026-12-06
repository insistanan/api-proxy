package insights

import (
	"context"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func TestChatMessages_UpdatesOnlyReturnedWhenRefreshRequested(t *testing.T) {
	path := filepath.Join(t.TempDir(), "insights.db")
	store, err := insights.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	for _, text := range []string{"one", "two"} {
		_, err = db.Exec(`INSERT INTO chat_messages(kind,member_key,content,visible_at,created_at) VALUES('text','gpt',?,1,1)`, text)
		require.NoError(t, err)
	}
	router := gin.New()
	registerForTest(t, router.Group("/api", middleware.AdminAuthMiddleware(&config.EnvConfig{ProxyAccessKey: "test-admin"})), nil, store, config.DefaultInsightsSettings())
	get := func(query string) string {
		request := httptest.NewRequest(http.MethodGet, "/api/insights/chat/messages?"+query, nil)
		request.Header.Set("x-api-key", "test-admin")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		return response.Body.String()
	}
	require.Contains(t, get("after=1"), `"updates":[]`)
	require.NotContains(t, get("after=1&refresh=1"), `"updates":[]`)
}

func TestSessionHead_ReportsExistenceWithoutLoadingTurns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "insights.db")
	store, err := insights.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.Exec(`INSERT INTO sessions(session_key, subagent) VALUES('chat:ok', 0), ('chat:sub', 1)`)
	require.NoError(t, err)
	router := gin.New()
	registerForTest(t, router.Group("/api", middleware.AdminAuthMiddleware(&config.EnvConfig{ProxyAccessKey: "test-admin"})), nil, store, config.DefaultInsightsSettings())
	head := func(key string) int {
		request := httptest.NewRequest(http.MethodHead, "/api/insights/sessions/"+base64.RawURLEncoding.EncodeToString([]byte(key)), nil)
		request.Header.Set("x-api-key", "test-admin")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		return response.Code
	}
	require.Equal(t, http.StatusNoContent, head("chat:ok"))
	require.Equal(t, http.StatusNotFound, head("chat:sub"))
	require.Equal(t, http.StatusNotFound, head("chat:missing"))
}
