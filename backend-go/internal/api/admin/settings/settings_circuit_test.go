package settings

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func newCircuitTestRouter(t *testing.T) (*gin.Engine, *config.ConfigManager) {
	t.Helper()
	cm, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cm.Close()) })

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/settings/circuit-breaker", GetCircuitBreaker(cm))
	r.PUT("/settings/circuit-breaker", SetCircuitBreaker(cm))
	return r, cm
}

func circuitRequest(t *testing.T, r *gin.Engine, method, body string, want int) map[string]any {
	t.Helper()
	req := httptest.NewRequest(method, "/settings/circuit-breaker", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, want, w.Code, w.Body.String())
	var payload map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &payload))
	return payload
}

func TestCircuitBreakerSettingsRoundTrip(t *testing.T) {
	r, cm := newCircuitTestRouter(t)

	got := circuitRequest(t, r, http.MethodGet, "", http.StatusOK)
	require.Equal(t, true, got["circuitBreakerEnabled"])
	modes, ok := got["circuitBreakerByProtocol"].(map[string]any)
	require.True(t, ok)
	for _, kind := range config.ChannelKinds() {
		require.Equalf(t, true, modes[kind], "%s 默认应启用熔断", kind)
	}

	circuitRequest(t, r, http.MethodPut, `{"protocol":"responses","enabled":false}`, http.StatusOK)
	require.False(t, cm.GetCircuitBreakerEnabledForProtocol("responses"))
	require.True(t, cm.GetCircuitBreakerEnabledForProtocol("messages"))

	got = circuitRequest(t, r, http.MethodGet, "", http.StatusOK)
	modes = got["circuitBreakerByProtocol"].(map[string]any)
	require.Equal(t, false, modes["responses"])
}

func TestCircuitBreakerSettingsRejectsBadInput(t *testing.T) {
	r, cm := newCircuitTestRouter(t)

	circuitRequest(t, r, http.MethodPut, `{}`, http.StatusBadRequest)
	circuitRequest(t, r, http.MethodPut, `{"enabled":true,"protocol":"nope"}`, http.StatusBadRequest)
	// 非法请求不得写入配置。
	require.True(t, cm.GetCircuitBreakerEnabledForProtocol("messages"))
}
