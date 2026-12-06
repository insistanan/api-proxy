package insights

import (
	"context"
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
	"insistanan/api-proxy/internal/storage/sqlitedb"
)

func TestClearRoutes_RequireAdminExactConfirmationAndIdleTasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "insights.db")
	store, err := insights.Open(context.Background(), path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	db, err := sqlitedb.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	router := gin.New()
	registerForTest(t, router.Group("/api", middleware.AdminAuthMiddleware(&config.EnvConfig{ProxyAccessKey: "test-admin"})), nil, store, config.DefaultInsightsSettings())
	request := func(path, body, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-api-key", key)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	for _, test := range []struct{ path, confirmation, wrong string }{
		{"/api/insights/materials/clear", `{"confirm":"清空素材"}`, `{"confirm":"清空群聊"}`},
		{"/api/insights/chat/clear", `{"confirm":"清空群聊"}`, `{"confirm":"清空素材"}`},
	} {
		require.Equal(t, http.StatusUnauthorized, request(test.path, test.confirmation, "").Code)
		for _, body := range []string{"", "null", `{}`, test.wrong, `{"confirm":true}`, `{"confirm":"清空素材","force":true}`, test.confirmation + `{}`, test.confirmation + `bad`, strings.Repeat("x", 4097)} {
			response := request(test.path, body, "test-admin")
			require.Equal(t, http.StatusBadRequest, response.Code, response.Body.String())
		}
		_, err = db.Exec(`INSERT INTO review_tasks(task_id, status) VALUES ('running', 'running')`)
		require.NoError(t, err)
		response := request(test.path, test.confirmation, "test-admin")
		require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
		_, err = db.Exec(`UPDATE review_tasks SET status='cancelled' WHERE task_id='running'`)
		require.NoError(t, err)
		response = request(test.path, test.confirmation, "test-admin")
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.JSONEq(t, `{"ok":true}`, response.Body.String())
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		_, err = db.Exec(`DELETE FROM review_tasks`)
		require.NoError(t, err)
	}
	// 存储已关闭的真实错误必须返回 500，不能被报告成清空成功。
	require.NoError(t, store.Close())
	response := request("/api/insights/chat/clear", `{"confirm":"清空群聊"}`, "test-admin")
	require.Equal(t, http.StatusInternalServerError, response.Code, response.Body.String())
}
