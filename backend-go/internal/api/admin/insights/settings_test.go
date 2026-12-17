package insights

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
)

func TestUpdateInsightsSettings_WakesOnValidSaveAndSkipsOnValidationError(t *testing.T) {
	gin.SetMode(gin.TestMode)
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })

	wakeCount := 0
	router := gin.New()
	router.PUT("/insights/settings", UpdateSettings(manager, func() { wakeCount++ }))

	put := func(payload config.InsightsSettings) *httptest.ResponseRecorder {
		raw, err := json.Marshal(payload)
		require.NoError(t, err)
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/insights/settings", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		return rec
	}

	// 校验失败时不得唤醒后台任务。
	invalid := manager.GetInsightsSettings()
	invalid.GroupChat.IntervalMinutes = 1
	rec := put(invalid)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.Equal(t, 0, wakeCount)

	// 正常保存后应立即唤醒后台循环并返回生效设置。
	valid := manager.GetInsightsSettings()
	valid.Review.AutoEnabled = true
	rec = put(valid)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, wakeCount)
	require.True(t, manager.GetInsightsSettings().Review.AutoEnabled)
}
