package logs

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestRequestQueriesRejectInvalidFiltersBeforeStorage(t *testing.T) {
	for _, query := range []string{"type=typo", "status=typo", "compare=maybe", "dimensionSort=typo", "duration=-1h", "interval=-1m"} {
		t.Run(query, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/api/request-stats?"+query, nil)
			GetRequestStats(nil)(c)
			require.Equal(t, 400, w.Code)
		})
	}
	for _, status := range []string{"completed", "failed", "cancelled", "interrupted", "blocked", "unknown"} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("GET", "/api/request-stats?status="+status+"&dimensionSort=volume", nil)
		require.True(t, validateLogQuery(c, true))
	}
}

func TestRequestLogs_PageAndTimeBoundaries(t *testing.T) {
	const stamp = "2026-11-01T12:30:00.123Z"
	router := gin.New()
	router.GET("/request-logs", GetRequestLogs(nil))

	for _, tc := range []struct {
		query string
		code  int
		body  string
	}{
		{"limit=17&from=" + stamp, http.StatusOK, `{"logs":[],"limit":17,"total":0,"page":1,"pageSize":17}`},
		{"limit=50&pageSize=100&page=2&from=" + stamp + "&to=" + stamp, http.StatusOK, `{"logs":[],"limit":100,"total":0,"page":2,"pageSize":100}`},
		{"limit=51&pageSize=100", http.StatusBadRequest, `{"error":"limit 必须在 1～50 之间"}`},
		{"pageSize=101", http.StatusBadRequest, `{"error":"pageSize 必须在 1～100 之间"}`},
		{"page=%201", http.StatusBadRequest, `{"error":"invalid page"}`},
	} {
		t.Run(tc.query, func(t *testing.T) {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/request-logs?"+tc.query, nil))
			require.Equal(t, tc.code, response.Code)
			require.JSONEq(t, tc.body, response.Body.String())
		})
	}
}

func TestRequestQueries_FilterInternalCalls(t *testing.T) {
	store, err := logger.Open(filepath.Join(t.TempDir(), "logs.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	requests := metrics.NewRequestLogStore(store)
	kinds := []string{
		"search", "cmd_gate", "llmgate", "skill_translation",
		"insights_review", "insights_profile", "insights_summary", "insights_persona", "insights_avatar", "insights_chat",
	}
	for _, kind := range append([]string{"responses"}, kinds...) {
		requests.Record(metrics.RequestLogEntry{
			AttemptLog: metrics.AttemptLog{
				RequestID: kind, AttemptID: kind + "-1", APIType: kind, Status: "completed", Success: true,
			},
		})
	}
	require.NoError(t, store.Flush())

	router := gin.New()
	router.GET("/api/request-logs", GetRequestLogs(requests))
	router.GET("/api/request-stats", GetRequestStats(store))

	get := func(t *testing.T, path string, target any) {
		t.Helper()
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, response.Code, response.Body.String())
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), target))
	}

	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			var page struct {
				Logs  []metrics.RequestLogEntry `json:"logs"`
				Total int64                     `json:"total"`
			}
			get(t, "/api/request-logs?type="+kind, &page)
			require.Equal(t, int64(1), page.Total)
			require.Len(t, page.Logs, 1)
			require.Equal(t, kind, page.Logs[0].APIType)

			var stats logger.RequestStatsResult
			get(t, "/api/request-stats?compare=false&type="+kind, &stats)
			require.Equal(t, int64(1), stats.Summary.TotalRequests)
			require.Len(t, stats.Protocols, 1)
			require.Equal(t, kind, stats.Protocols[0].Name)
		})
	}
}
