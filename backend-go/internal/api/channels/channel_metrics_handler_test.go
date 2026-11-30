package channels

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestGlobalStatsHistory_AcceptsNonPositiveRange(t *testing.T) {
	r := gin.New()
	r.GET("/global", GetGlobalStatsHistory(&metrics.MetricsManager{}))

	t.Run("非正时长返回空数组", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/global?duration=0s", nil))

		var resp metrics.GlobalStatsHistoryResponse
		require.Equal(t, http.StatusOK, w.Code)
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.Equal(t, "0s", resp.Summary.Duration)
		require.Equal(t, []metrics.GlobalHistoryDataPoint{}, resp.DataPoints)
	})

	t.Run("非正分段按一分钟处理", func(t *testing.T) {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/global?duration=2m&interval=-1m", nil))

		var resp metrics.GlobalStatsHistoryResponse
		require.Equal(t, http.StatusOK, w.Code)
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		require.GreaterOrEqual(t, len(resp.DataPoints), 2)
		require.Equal(t, time.Minute, resp.DataPoints[1].Timestamp.Sub(resp.DataPoints[0].Timestamp))
	})
}

func TestChannelHistory_ValidatesRangeBeforeChannelLookup(t *testing.T) {
	r := gin.New()
	r.GET("/channels", GetChannelMetricsHistoryByKind(nil, nil, scheduler.ChannelKindMessages))
	r.GET("/channels/:id/keys", GetChannelKeyMetricsHistoryByKind(nil, nil, scheduler.ChannelKindMessages))

	for _, tt := range []struct {
		path string
		want string
	}{
		{"/channels?duration=0s", "Invalid duration parameter"},
		{"/channels?duration=today", "Invalid duration parameter"},
		{"/channels?interval=-1m", "Invalid interval parameter"},
		{"/channels/invalid/keys?duration=0s", "Invalid duration parameter. Use: 1h, 6h, 24h, or today"},
		{"/channels/invalid/keys?duration=today&interval=-1m", "Invalid interval parameter"},
		{"/channels/invalid/keys?duration=today", "Invalid channel ID"},
	} {
		t.Run(tt.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tt.path, nil))

			var resp map[string]string
			require.Equal(t, http.StatusBadRequest, w.Code)
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			require.Equal(t, tt.want, resp["error"])
		})
	}
}
