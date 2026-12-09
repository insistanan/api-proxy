package decisions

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
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

func TestQuickTest_StrictDecisionsUpstream(t *testing.T) {
	observed := make(chan map[string]interface{}, 2)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		observed <- payload
		w.Header().Set("Content-Type", "application/json")
		if _, exists := payload["metadata"]; exists {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"decision request 的扩展字段 \"metadata\" 未由 adapter 声明"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"model":"cloudflare/clef-flash","answers":{"result":{"type":"choice","choice":"travel"}}}`))
	}))
	defer upstream.Close()
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfg.Close()) })
	require.NoError(t, cfg.SetFuzzyModeForProtocol("decisions", false))
	_, err = cfg.AddChannel("decisions", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "strict", BaseURL: upstream.URL, ServiceType: "openai", APIKeys: []string{"fixture-key"}}})
	require.NoError(t, err)
	metric := metrics.NewMetricsManager()
	t.Cleanup(metric.Stop)
	sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{scheduler.ChannelKindDecisions: metric}, nil, nil)
	t.Cleanup(sch.Stop)
	router := gin.New()
	env := config.DefaultEnvConfig()
	env.ProxyAccessKey = "fixture-access"
	router.POST("/v1/decisions", Handler(env, cfg, sch))
	body := `{"model":"cloudflare/clef-flash","state":{"message":"查询航班"},"questions":{"result":{"type":"choice","instructions":"判断意图","criteria":{"travel":"出行","other":"其他"}}},"metadata":{"channel_index":0,"purpose":"quick_test","user_id":"fixture-session","session_id":"fixture-session","thread_id":"fixture-thread"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/decisions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer fixture-access")
	req.Header.Set("X-Proxy-Purpose", "quick_test")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	require.Contains(t, response.Body.String(), `"choice":"travel"`)
	select {
	case payload := <-observed:
		require.NotContains(t, payload, "metadata")
		require.Equal(t, "cloudflare/clef-flash", payload["model"])
		require.Equal(t, map[string]interface{}{"message": "查询航班"}, payload["state"])
		require.Contains(t, payload["questions"], "result")
	default:
		t.Fatal("未调用选定的决策渠道")
	}
}
