package channelcrud

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func probeConfig(t *testing.T) *config.ConfigManager {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	data, err := json.Marshal(config.Config{Settings: config.SettingsConfig{Gateway: config.DefaultGatewaySettings(), Schedules: config.DefaultScheduleSettings()}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0600))
	manager, err := config.NewConfigManager(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	return manager
}

func TestProbeURL_ResponseHeadersWithoutCredentialsOrRedirects(t *testing.T) {
	cfg := probeConfig(t)
	for _, status := range []int{200, 302, 401, 404, 405, 500, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, http.MethodHead, r.Method)
				require.Empty(t, r.Header.Get("Authorization"))
				require.Empty(t, r.Header.Get("x-api-key"))
				require.Equal(t, "/v1/responses?probe=yes", r.URL.RequestURI())
				w.Header().Set("Location", "/must-not-follow")
				w.WriteHeader(status)
			}))
			defer server.Close()
			upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
				BaseURL: server.URL + "/v1/responses?probe=yes", ProxyMode: "direct", APIKeys: []string{"never-send"},
			}}
			result, err := ProbeURL(context.Background(), cfg, upstream)
			require.NoError(t, err)
			require.Equal(t, status, result.StatusCode)
			require.Equal(t, status < 500, result.Reachable)
			require.GreaterOrEqual(t, result.LatencyMS, float64(0))
			require.LessOrEqual(t, result.LatencyMS, float64(URLProbeTimeout.Milliseconds()))
		})
	}
}

func TestProbeURL_ValidatesAddressAndHonorsProxyTLSAndCancellation(t *testing.T) {
	cfg := probeConfig(t)
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ProxyMode: "direct"}}
	for _, address := range []string{"", "file:///tmp/test", "https://", "https://user:pass@example.com", "https://example.com/#fragment"} {
		upstream.BaseURL = address
		_, err := ProbeURL(context.Background(), cfg, upstream)
		require.True(t, config.IsConfigError(err))
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer server.Close()
	upstream.BaseURL = server.URL
	result, err := ProbeURL(context.Background(), cfg, upstream)
	require.NoError(t, err)
	require.False(t, result.Reachable)
	upstream.InsecureSkipVerify = true
	result, err = ProbeURL(context.Background(), cfg, upstream)
	require.NoError(t, err)
	require.True(t, result.Reachable)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = ProbeURL(ctx, cfg, upstream)
	require.ErrorIs(t, err, context.Canceled)
	ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	result, err = ProbeURL(ctx, cfg, upstream)
	require.NoError(t, err)
	require.False(t, result.Reachable)
	require.Contains(t, result.Error, "超时")
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "http://unresolvable.invalid/path", r.URL.String())
		w.WriteHeader(204)
	}))
	defer proxy.Close()
	upstream.BaseURL, upstream.ProxyMode, upstream.ProxyURL = "http://unresolvable.invalid/path", "custom", proxy.URL
	result, err = ProbeURL(context.Background(), cfg, upstream)
	require.NoError(t, err)
	require.Equal(t, 204, result.StatusCode)
}
