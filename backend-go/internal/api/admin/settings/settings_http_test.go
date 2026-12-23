package settings

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
)

func TestScheduleSettings_SavingAnOlderFormPreservesDisguise(t *testing.T) {
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfg.Close()) })
	schedules := cfg.GetScheduleConfig()
	disguise := cfg.GetSettings().Disguise
	require.True(t, disguise.AutoUpdateFromRegistry)
	disguise.AutoUpdateFromRegistry = false
	require.NoError(t, cfg.PatchSettings(config.SettingsPatch{Disguise: &disguise}))
	schedules.DisguiseSyncMinutes = 60
	require.NoError(t, cfg.UpdateScheduleConfig(schedules))
	require.False(t, cfg.GetSettings().Disguise.AutoUpdateFromRegistry)
	require.Equal(t, 60, cfg.GetScheduleConfig().DisguiseSyncMinutes)
}

func TestProtocolSettings_RequireExplicitIdentityAndConfirmWrites(t *testing.T) {
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfg.Close()) })
	put := func(handler http.HandlerFunc, body string, status int) string {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/", strings.NewReader(body)))
		require.Equal(t, status, rec.Code, body)
		return rec.Body.String()
	}
	for _, body := range []string{
		`{"protocol":"messages","enabled":true}`,
		`{"identity":"off"}`, `{"protocol":"chat"}`, `{"protocol":"images","identity":"off"}`,
		`{"protocol":"chat","identity":"unknown"}`, `{"protocol":"gemini","identity":"off"}`,
		`{"protocol":"chat","identity":"off","enabled":true}`, `{"protocol":"chat","identity":"codex"} {}`,
	} {
		put(SetClientDisguise(cfg), body, http.StatusBadRequest)
	}
	require.Equal(t, config.ClientDisguiseOff, cfg.ClientDisguiseByProtocolSnapshot()["chat"])
	body := `{"protocol":"chat","identity":"codex"}`
	require.JSONEq(t, body, put(SetClientDisguise(cfg), body, http.StatusOK))
	require.Equal(t, config.ClientDisguiseCodex, cfg.ClientDisguiseByProtocolSnapshot()["chat"])
	for _, tc := range []struct {
		handler http.HandlerFunc
		field   string
		get     func(string) bool
	}{
		{SetFuzzyMode(cfg), "fuzzyModeEnabled", cfg.GetFuzzyModeEnabledForProtocol},
		{SetCircuitBreaker(cfg), "circuitBreakerEnabled", cfg.GetCircuitBreakerEnabledForProtocol},
	} {
		for _, invalid := range []string{`{"protocol":"chat"}`, `{"protocol":"invalid","enabled":false}`, `{"protocol":null,"enabled":false}`, `{"protcol":"chat","enabled":false}`} {
			put(tc.handler, invalid, http.StatusBadRequest)
		}
		result := put(tc.handler, `{"protocol":"chat","enabled":false}`, http.StatusOK)
		require.JSONEq(t, `{"success":true,"protocol":"chat","`+tc.field+`":false}`, result)
		require.False(t, tc.get("chat"))
		require.True(t, tc.get("messages"))
		put(tc.handler, `{"enabled":true}`, http.StatusOK)
		require.True(t, tc.get("chat"))
	}
}
