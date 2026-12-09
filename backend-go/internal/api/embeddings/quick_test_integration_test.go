package embeddings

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

func TestQuickTest_StrictEmbeddingsUpstream(t *testing.T) {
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
			_, _ = w.Write([]byte(`{"error":{"message":"Unrecognized request argument: metadata"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","data":[{"object":"embedding","index":0,"embedding":[1,0]}],"model":"cloudflare/clef","usage":{"prompt_tokens":1,"total_tokens":1}}`))
	}))
	defer upstream.Close()
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfg.Close()) })
	require.NoError(t, cfg.SetFuzzyModeForProtocol("embeddings", true))
	_, err = cfg.AddChannel("embeddings", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "strict", BaseURL: upstream.URL, ServiceType: "openai", APIKeys: []string{"fixture-key"}}})
	require.NoError(t, err)
	metric := metrics.NewMetricsManager()
	t.Cleanup(metric.Stop)
	sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{scheduler.ChannelKindEmbeddings: metric}, nil, nil)
	t.Cleanup(sch.Stop)
	router := gin.New()
	env := config.DefaultEnvConfig()
	env.ProxyAccessKey = "fixture-access"
	router.POST("/v1/embeddings", Handler(env, cfg, sch))
	body := `{"model":"cloudflare/clef","input":["小猫坐在窗边晒太阳。"],"encoding_format":"float","metadata":{"channel_index":0,"purpose":"quick_test","user_id":"fixture-session","session_id":"fixture-session","thread_id":"fixture-thread"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer fixture-access")
	req.Header.Set("X-Proxy-Purpose", "quick_test")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	select {
	case payload := <-observed:
		require.NotContains(t, payload, "metadata")
		require.Equal(t, "cloudflare/clef", payload["model"])
		require.Equal(t, []interface{}{"小猫坐在窗边晒太阳。"}, payload["input"])
		require.Equal(t, "float", payload["encoding_format"])
	default:
		t.Fatal("未调用选定的向量渠道")
	}
}
