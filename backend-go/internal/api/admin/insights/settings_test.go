package insights

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/middleware"
	"insistanan/api-proxy/internal/insights"
)

func TestSettings_RequireAdminAndPersistValidConfiguration(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	router := gin.New()
	store, err := insights.Open(context.Background(), filepath.Join(t.TempDir(), "insights.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	registerForTest(t, router.Group("/api", middleware.AdminAuthMiddleware(&config.EnvConfig{ProxyAccessKey: "test-admin"})), manager, store, config.DefaultInsightsSettings())
	request := func(method, body, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/insights/settings", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", key)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		require.Equal(t, http.StatusUnauthorized, request(method, `{}`, "").Code)
	}
	response := request(http.MethodGet, "", "test-admin")
	require.Equal(t, http.StatusOK, response.Code)
	require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	var settings config.InsightsSettings
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &settings))
	require.Equal(t, config.DefaultInsightsSettings(), settings)
	response = request(http.MethodPut, `{"review":{"autoEnabled":true,"model":" claude "},"groupChat":{"enabled":true,"timedSpeech":false,"intervalMinutes":5,"dailyCallLimit":1}}`, "test-admin")
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &settings))
	require.True(t, settings.Review.AutoEnabled)
	require.Equal(t, "claude", settings.Review.Model)
	require.False(t, settings.GroupChat.TimedSpeech)
	require.Equal(t, settings, manager.GetInsightsSettings())

	for _, body := range []string{`{}`, `null`, `{"review":null}`, `{"groupChat":{"intervalMinutes":0,"dailyCallLimit":60}}`, `{"groupChat":{"intervalMinutes":30,"dailyCallLimit":1001}}`, `{"groupChat":{"enabled":"true"}}`, `{"unknown":true}`} {
		response := request(http.MethodPut, body, "test-admin")
		require.Equal(t, http.StatusBadRequest, response.Code, body+": "+response.Body.String())
		require.Equal(t, settings, manager.GetInsightsSettings())
	}
}
