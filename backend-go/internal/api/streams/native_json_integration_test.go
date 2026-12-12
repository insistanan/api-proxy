package streams_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/api/decisions"
	"insistanan/api-proxy/internal/api/embeddings"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
	"insistanan/api-proxy/internal/storage/metrics"
)

type strictNativeJSONCase struct {
	protocol               string
	handler                func(*config.EnvConfig, *config.ConfigManager, *scheduler.ChannelScheduler) gin.HandlerFunc
	fuzzy                  bool
	request, reply, reject string
	verify                 func(*testing.T, *httptest.ResponseRecorder, map[string]interface{})
}

func TestQuickTest_StrictEmbeddingsUpstream(t *testing.T) {
	checkStrictNativeJSON(t, strictNativeJSONCase{
		protocol: "embeddings", handler: embeddings.Handler, fuzzy: true,
		request: `{"model":"cloudflare/clef","input":["小猫坐在窗边晒太阳。"],"encoding_format":"float","metadata":{"channel_index":0,"purpose":"quick_test","user_id":"fixture-session","session_id":"fixture-session","thread_id":"fixture-thread"}}`,
		reply:   `{"object":"list","data":[{"object":"embedding","index":0,"embedding":[1,0]}],"model":"cloudflare/clef","usage":{"prompt_tokens":1,"total_tokens":1}}`,
		reject:  `{"error":{"message":"Unrecognized request argument: metadata"}}`,
		verify: func(t *testing.T, _ *httptest.ResponseRecorder, payload map[string]interface{}) {
			require.Equal(t, "cloudflare/clef", payload["model"])
			require.Equal(t, []interface{}{"小猫坐在窗边晒太阳。"}, payload["input"])
			require.Equal(t, "float", payload["encoding_format"])
		},
	})
}

func TestQuickTest_StrictDecisionsUpstream(t *testing.T) {
	checkStrictNativeJSON(t, strictNativeJSONCase{
		protocol: "decisions", handler: decisions.Handler, fuzzy: false,
		request: `{"model":"cloudflare/clef-flash","state":{"message":"查询航班"},"questions":{"result":{"type":"choice","instructions":"判断意图","criteria":{"travel":"出行","other":"其他"}}},"metadata":{"channel_index":0,"purpose":"quick_test","user_id":"fixture-session","session_id":"fixture-session","thread_id":"fixture-thread"}}`,
		reply:   `{"model":"cloudflare/clef-flash","answers":{"result":{"type":"choice","choice":"travel"}}}`,
		reject:  `{"error":{"message":"decision request 的扩展字段 \"metadata\" 未由 adapter 声明"}}`,
		verify: func(t *testing.T, response *httptest.ResponseRecorder, payload map[string]interface{}) {
			require.Contains(t, response.Body.String(), `"choice":"travel"`)
			require.Equal(t, "cloudflare/clef-flash", payload["model"])
			require.Equal(t, map[string]interface{}{"message": "查询航班"}, payload["state"])
			require.Contains(t, payload["questions"], "result")
		},
	})
}

func checkStrictNativeJSON(t *testing.T, tc strictNativeJSONCase) {
	t.Helper()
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
			_, _ = w.Write([]byte(tc.reject))
			return
		}
		_, _ = w.Write([]byte(tc.reply))
	}))
	defer upstream.Close()
	cfg, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, cfg.Close()) })
	require.NoError(t, cfg.SetFuzzyModeForProtocol(tc.protocol, tc.fuzzy))
	_, err = cfg.AddChannel(tc.protocol, config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{Name: "strict", BaseURL: upstream.URL, ServiceType: "openai", APIKeys: []string{"fixture-key"}}})
	require.NoError(t, err)
	metric := metrics.NewMetricsManager()
	t.Cleanup(metric.Stop)
	sch := scheduler.NewChannelScheduler(cfg, map[scheduler.ChannelKind]*metrics.MetricsManager{scheduler.ChannelKind(tc.protocol): metric}, nil, nil)
	t.Cleanup(sch.Stop)
	router := gin.New()
	env := config.DefaultEnvConfig()
	env.ProxyAccessKey = "fixture-access"
	path := "/v1/" + tc.protocol
	router.POST(path, tc.handler(env, cfg, sch))
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(tc.request))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer fixture-access")
	req.Header.Set("X-Proxy-Purpose", "quick_test")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	select {
	case payload := <-observed:
		require.NotContains(t, payload, "metadata")
		tc.verify(t, response, payload)
	default:
		t.Fatalf("未调用选定的 %s 渠道", tc.protocol)
	}
}
