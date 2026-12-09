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
	domain "insistanan/api-proxy/internal/insights"
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func TestMemberRoutingAPI_AuthenticatedOptionsAndValidatedEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "insights.db")
	store, err := domain.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.Exec(`INSERT INTO members(member_key,persona,top_model) VALUES('gpt','人设','old')`)
	require.NoError(t, err)
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	_, err = manager.AddChannel("chat", config.UpstreamConfig{
		UpstreamIdentity:     config.UpstreamIdentity{ID: "stable", Name: "测试渠道", BaseURL: "https://example.invalid", APIKeys: []string{"private-fixture-key"}},
		UpstreamModelRouting: config.UpstreamModelRouting{ModelMapping: map[string][]string{"alias": {"actual"}}},
	})
	require.NoError(t, err)
	router := gin.New()
	for _, status := range []string{config.ChannelStatusSuspended, config.ChannelStatusDisabled, config.ChannelStatusDeprecated} {
		_, err := manager.AddChannel("responses", config.UpstreamConfig{
			UpstreamIdentity:   config.UpstreamIdentity{ID: status, Name: "hidden-" + status, BaseURL: "https://example.invalid", APIKeys: []string{"fixture"}},
			UpstreamScheduling: config.UpstreamScheduling{Status: status},
		})
		require.NoError(t, err)
	}
	registerForTest(t, router.Group("/api", middleware.AdminAuthMiddleware(&config.EnvConfig{ProxyLoginKey: "test-admin"})), manager, store, config.DefaultInsightsSettings())
	request := func(method, path, body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/insights/chat"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("x-api-key", key)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, http.StatusUnauthorized, request("GET", "/route-options", "", "").Code)
	w := request("GET", "/route-options", "", "test-admin")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NotContains(t, w.Body.String(), "private-fixture-key")
	require.NotContains(t, w.Body.String(), "hidden-")
	require.NotContains(t, w.Body.String(), `"alias"`)
	require.Contains(t, w.Body.String(), `"actual"`)
	for _, route := range []string{`{"protocol":"images"}`, `{"poolId":"default"}`, `{"protocol":"chat","poolId":"removed"}`, `{"protocol":"responses","channelId":"stable"}`} {
		w := request("PUT", "/members/gpt", `{"persona":"人设","routing":`+route+`}`, "test-admin")
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	}
	route := domain.MemberRouting{Protocol: "chat", PoolID: "default", ChannelID: "stable", Model: "custom-actual"}
	body, err := json.Marshal(domain.MemberEdit{Nickname: "昵称", Persona: "人设", Routing: &route})
	require.NoError(t, err)
	w = request("PUT", "/members/gpt", string(body), "test-admin")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = request("GET", "/members", "", "test-admin")
	var result struct {
		Members []domain.Member `json:"members"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
	require.Len(t, result.Members, 1)
	require.Equal(t, route, result.Members[0].Routing)
}
