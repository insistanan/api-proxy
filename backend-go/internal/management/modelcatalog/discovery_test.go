package modelcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
)

func newTestConfigManager(t *testing.T, cfg config.Config) *config.ConfigManager {
	t.Helper()
	if cfg.Settings.Gateway == (config.GatewaySettings{}) {
		cfg.Settings.Gateway = config.DefaultGatewaySettings()
	}
	cfg.Settings.Schedules = config.DefaultScheduleSettings()
	path := filepath.Join(t.TempDir(), "config.json")
	raw, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o644))
	manager, err := config.NewConfigManager(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = manager.Close() })
	return manager
}

func modelIDs(models []ModelEntry) []string {
	ids := make([]string, 0, len(models))
	for _, model := range models {
		ids = append(ids, model.ID)
	}
	return ids
}

func TestDiscoverUpstreamModels_CollectsAllPages(t *testing.T) {
	cm := newTestConfigManager(t, config.Config{})
	for _, tc := range []struct {
		service string
		first   string
		second  string
		bodies  [2]string
		want    []string
	}{
		{
			service: "anthropic",
			first:   "/v1/models?limit=1000",
			second:  "/v1/models?after_id=claude-sonnet-4&limit=1000",
			bodies: [2]string{
				`{"data":[{"id":"claude-sonnet-4"}],"has_more":true,"last_id":"claude-sonnet-4"}`,
				`{"data":[{"id":"claude-sonnet-4"},{"id":"claude-opus-4"}]}`,
			},
			want: []string{"claude-opus-4", "claude-sonnet-4"},
		},
		{
			service: "gemini",
			first:   "/v1beta/models?pageSize=100",
			second:  "/v1beta/models?pageSize=100&pageToken=next",
			bodies: [2]string{
				`{"models":[{"name":"models/gemini-2.5-pro"}],"nextPageToken":"next"}`,
				`{"models":[{"name":"models/gemini-2.5-pro"},{"name":"models/gemini-2.5-flash"}]}`,
			},
			want: []string{"gemini-2.5-flash", "gemini-2.5-pro"},
		},
	} {
		t.Run(tc.service, func(t *testing.T) {
			seen := make(chan string, maxModelListPages)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path := r.URL.RequestURI()
				seen <- path
				switch path {
				case tc.first:
					_, _ = w.Write([]byte(tc.bodies[0]))
				case tc.second:
					_, _ = w.Write([]byte(tc.bodies[1]))
				default:
					http.Error(w, "unexpected models request", http.StatusBadRequest)
				}
			}))
			defer server.Close()

			upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: tc.service, BaseURL: server.URL, ProxyMode: "direct"}}
			result, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
			require.NoError(t, err)
			require.Len(t, seen, 2)
			require.Equal(t, tc.first, <-seen)
			require.Equal(t, tc.second, <-seen)
			require.Equal(t, tc.want, modelIDs(result.Data))
			for _, model := range result.Data {
				require.Equal(t, tc.service, model.OwnedBy)
			}
		})
	}
}

func TestDiscoveryDoesNotRetryAuthenticationOrMalformedPages(t *testing.T) {
	cm := newTestConfigManager(t, config.Config{})
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusOK} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`invalid-json`))
		}))
		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: "openai", BaseURL: server.URL, ProxyMode: "direct"}}
		_, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
		server.Close()
		require.Error(t, err)
		require.Equal(t, 1, calls, "认证、限流及坏响应不能重新猜协议")
	}
}

func TestGeminiDiscoveryRejectsRepeatedCursorWithoutLeakingKey(t *testing.T) {
	cm := newTestConfigManager(t, config.Config{})
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		require.Empty(t, r.URL.Query().Get("key"))
		require.Equal(t, "fixture-key", r.Header.Get("x-goog-api-key"))
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-test"}],"nextPageToken":"repeat"}`))
	}))
	defer server.Close()
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: "gemini", BaseURL: server.URL, ProxyMode: "direct"}}
	_, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
	require.ErrorContains(t, err, "游标重复")
	require.Equal(t, 2, calls)

	cause := errors.New("TLS fixture-key")
	networkErr := &url.Error{Op: "Get", URL: "https://user:password@example.test/models?key=fixture-key", Err: cause}
	err = upstreamreq.RedactError(networkErr, []string{networkErr.URL}, "fixture-key")
	require.NotContains(t, err.Error(), "fixture-key")
	require.NotContains(t, err.Error(), "password")
	require.ErrorIs(t, err, cause)
	nested := &url.Error{Op: "proxy", URL: "https://proxy:other-password@proxy.test?token=secret", Err: errors.New("TLS other-password")}
	networkErr.Err = nested
	err = upstreamreq.RedactError(networkErr, []string{networkErr.URL}, "fixture-key")
	require.NotContains(t, err.Error(), "other-password")
	require.NotContains(t, err.Error(), "token=secret")
	require.ErrorIs(t, err, nested)
}
func TestParseModelsFlexibleFormats(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		body         string
		wantContains []string
		wantCount    int
	}{
		{
			name:         "openai standard",
			body:         `{"object":"list","data":[{"id":"gpt-4","object":"model"},{"id":"gpt-4o","object":"model"}]}`,
			wantContains: []string{"gpt-4", "gpt-4o"},
			wantCount:    2,
		},
		{
			name:         "string array data",
			body:         `{"code":0,"data":["deepseek-chat","deepseek-reasoner"]}`,
			wantContains: []string{"deepseek-chat", "deepseek-reasoner"},
			wantCount:    2,
		},
		{
			name:         "bare string array",
			body:         `["model-a","model-b"]`,
			wantContains: []string{"model-a", "model-b"},
			wantCount:    2,
		},
		{
			name:         "nested data envelope",
			body:         `{"success":true,"data":{"data":[{"id":"claude-sonnet-4"}]}}`,
			wantContains: []string{"claude-sonnet-4"},
			wantCount:    1,
		},
		{
			name:         "models name objects",
			body:         `{"models":[{"name":"llama3:8b"},{"model":"qwen2.5:7b"}]}`,
			wantContains: []string{"llama3:8b", "qwen2.5:7b"},
			wantCount:    2,
		},
		{
			name:         "result wrapper",
			body:         `{"result":[{"model_id":"glm-4"},{"modelName":"glm-4-flash"}]}`,
			wantContains: []string{"glm-4", "glm-4-flash"},
			wantCount:    2,
		},
		{
			name:         "preferred container after an empty candidate",
			body:         "\ufeff" + `["llama3:8b",{"data":[null],"models":[{"display_name":"qwen2.5:7b"}],"id":"ignored-model"},"llama3:8b"]`,
			wantContains: []string{"llama3:8b", "qwen2.5:7b"},
			wantCount:    2,
		},
		{
			name:         "gemini native name prefix",
			body:         `{"models":[{"name":"models/gemini-2.0-flash","supportedGenerationMethods":["generateContent"]}]}`,
			wantContains: []string{"gemini-2.0-flash"},
			wantCount:    1,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseModelsFlexible([]byte(tt.body))
			require.NoError(t, err, "parseModelsFlexible() error = %v", err)
			require.False(t, tt.wantCount > 0 && len(got) != tt.wantCount, "len(got)=%d want %d; got=%v", len(got), tt.wantCount, got)
			set := make(map[string]bool, len(got))
			for _, id := range got {
				set[id] = true
			}
			for _, want := range tt.wantContains {
				require.True(t, set[want], "missing model %q in %v", want, got)
			}
		})
	}
}

func TestDiscoveryAttempts_CompatSuffixFallbacks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		service     string
		baseURL     string
		wantMethods []string
		wantURLs    []string
	}{
		{
			name:        "generic anthropic subpath",
			service:     "claude",
			baseURL:     "https://gateway.example.com/anthropic",
			wantMethods: []string{"anthropic", "anthropic-root", "anthropic", "anthropic-root"},
			wantURLs: []string{
				"https://gateway.example.com/anthropic/v1/models?limit=1000",
				"https://gateway.example.com/anthropic/models",
				"https://gateway.example.com/v1/models?limit=1000",
				"https://gateway.example.com/models",
			},
		},
		{
			name:        "longest compat suffix wins",
			service:     "claude",
			baseURL:     "https://api.z.ai/api/anthropic",
			wantMethods: []string{"anthropic", "anthropic-root", "anthropic", "anthropic-root"},
			wantURLs: []string{
				"https://api.z.ai/api/anthropic/v1/models?limit=1000",
				"https://api.z.ai/api/anthropic/models",
				"https://api.z.ai/v1/models?limit=1000",
				"https://api.z.ai/models",
			},
		},
		{
			name:        "bailian apps anthropic adds openai compatible",
			service:     "claude",
			baseURL:     "https://gateway.example.com/apps/anthropic",
			wantMethods: []string{"anthropic", "anthropic-root", "anthropic", "anthropic-root", "openai-v1"},
			wantURLs: []string{
				"https://gateway.example.com/apps/anthropic/v1/models?limit=1000",
				"https://gateway.example.com/apps/anthropic/models",
				"https://gateway.example.com/v1/models?limit=1000",
				"https://gateway.example.com/models",
				"https://gateway.example.com/compatible-mode/v1/models",
			},
		},
		{
			name:        "zhipu version segment keeps models before v1",
			service:     "openai",
			baseURL:     "https://open.bigmodel.cn/api/coding/paas/v4",
			wantMethods: []string{"openai-v1", "openai-root"},
			wantURLs: []string{
				"https://open.bigmodel.cn/api/coding/paas/v4/models",
				"https://open.bigmodel.cn/api/coding/paas/v4/v1/models",
			},
		},
		{
			name:        "openai v1 dedupes root and versioned",
			service:     "openai",
			baseURL:     "https://api.openai.com/v1",
			wantMethods: []string{"openai-v1"},
			wantURLs:    []string{"https://api.openai.com/v1/models"},
		},
		{
			name:        "gemini never strips compat suffix",
			service:     "gemini",
			baseURL:     "https://gateway.example.com/anthropic",
			wantMethods: []string{"gemini"},
			wantURLs:    []string{"https://gateway.example.com/anthropic/v1beta/models?pageSize=100"},
		},
		{
			name:        "hash suffix means full address",
			service:     "claude",
			baseURL:     "https://gateway.example.com/api/anthropic#",
			wantMethods: []string{"anthropic"},
			wantURLs:    []string{"https://gateway.example.com/api/anthropic/models?limit=1000"},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			attempts, err := discoveryAttempts(tt.service, tt.baseURL)
			require.NoError(t, err)
			require.Len(t, attempts, len(tt.wantURLs))
			for i, attempt := range attempts {
				require.Equal(t, tt.wantMethods[i], attempt.Method)
				require.Equal(t, tt.wantURLs[i], attempt.URL)
			}
		})
	}
}

func TestDiscoveryRetriesNextCandidateOn404And405(t *testing.T) {
	cm := newTestConfigManager(t, config.Config{})
	for _, status := range []int{http.StatusNotFound, http.StatusMethodNotAllowed} {
		calls := 0
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			if strings.HasPrefix(r.URL.Path, "/anthropic/") {
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"not found"}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4"}]}`))
		}))
		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
			Name: "兼容入口", ServiceType: "claude", BaseURL: server.URL + "/anthropic", ProxyMode: "direct",
		}}
		result, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
		server.Close()
		require.NoError(t, err)
		require.Equal(t, []string{"claude-sonnet-4"}, modelIDs(result.Data))
		require.Equal(t, 3, calls, "兼容子路径 404/405 后应继续尝试剥离后缀的候选")
	}
}

func TestDiscoveryStopsOnAuthenticationFailureAndRedactsBody(t *testing.T) {
	cm := newTestConfigManager(t, config.Config{})
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid api key fixture-key"}`))
	}))
	defer server.Close()

	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
		Name: "鉴权失败", ServiceType: "claude", BaseURL: server.URL + "/anthropic", ProxyMode: "direct",
	}}
	_, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
	require.Error(t, err)
	require.Equal(t, 1, calls, "401 说明鉴权失败，不能换路径重试")
	require.ErrorContains(t, err, "HTTP 401")
	require.NotContains(t, err.Error(), "fixture-key", "错误体中的密钥必须脱敏")
}

func TestAnthropicModelsAuthFollowsKeyFormat(t *testing.T) {
	t.Parallel()

	tests := []struct {
		apiKey            string
		wantXAPIKey       string
		wantAuthorization string
	}{
		{apiKey: "sk-ant-api03-fixture", wantXAPIKey: "sk-ant-api03-fixture"},
		{apiKey: "sk-ant-oat01-fixture", wantAuthorization: "Bearer sk-ant-oat01-fixture"},
		{apiKey: "third-party-key", wantAuthorization: "Bearer third-party-key"},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.apiKey, func(t *testing.T) {
			t.Parallel()
			req, err := http.NewRequest(http.MethodGet, "https://example.test/v1/models", nil)
			require.NoError(t, err)
			require.NoError(t, applyModelsAuth(req, tt.apiKey, "anthropic"))
			require.Equal(t, "2023-06-01", req.Header.Get("anthropic-version"))
			require.Equal(t, "api-proxy", req.Header.Get("User-Agent"))
			require.Equal(t, tt.wantXAPIKey, req.Header.Get("x-api-key"))
			require.Equal(t, tt.wantAuthorization, req.Header.Get("Authorization"))
		})
	}
}

func TestAnthropicPageFallsBackToOpenAIFormat(t *testing.T) {
	t.Parallel()

	page, err := parseAnthropicPage([]byte(`{"object":"list","data":[{"id":"glm-4.7"},{"id":"glm-4.5"}]}`))
	require.NoError(t, err)
	require.False(t, page.hasMore)
	require.Equal(t, []string{"glm-4.5", "glm-4.7"}, page.models)

	// 真正的空目录不能被误判成解析失败。
	empty, err := parseAnthropicPage([]byte(`{"data":[],"has_more":false}`))
	require.NoError(t, err)
	require.Empty(t, empty.models)
}

func TestBuildModelsURLs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		fn   func(string) string
		in   string
		want string
	}{
		{name: "versioned root", fn: buildVersionedModelsURL, in: "https://api.openai.com", want: "https://api.openai.com/v1/models"},
		{name: "versioned already v1", fn: buildVersionedModelsURL, in: "https://api.openai.com/v1", want: "https://api.openai.com/v1/models"},
		{name: "versioned hash skip", fn: buildVersionedModelsURL, in: "https://gateway.example.com/custom#", want: "https://gateway.example.com/custom/models"},
		{name: "strip chat completions", fn: buildVersionedModelsURL, in: "https://api.openai.com/v1/chat/completions", want: "https://api.openai.com/v1/models"},
		{name: "root models", fn: buildRootModelsURL, in: "https://example.com/v1", want: "https://example.com/v1/models"},
		{name: "ollama tags", fn: buildOllamaTagsURL, in: "http://127.0.0.1:11434", want: "http://127.0.0.1:11434/api/tags"},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := tt.fn(tt.in)
			require.False(t, got != tt.want, "got %q, want %q", got, tt.want)
		})
	}

	azureURL := buildAzureModelsURL("https://my-resource.openai.azure.com")
	require.False(t, !strings.HasPrefix(azureURL, "https://my-resource.openai.azure.com/openai/models?"), "unexpected azure url: %s", azureURL)
	require.True(t, strings.Contains(azureURL, "api-version="), "azure url missing api-version: %s", azureURL)

	geminiURL := buildGeminiModelsURL("https://generativelanguage.googleapis.com/v1beta")
	require.False(t, geminiURL != "https://generativelanguage.googleapis.com/v1beta/models", "unexpected gemini url: %s", geminiURL)
}

func TestParseAnthropicAndGeminiPages(t *testing.T) {
	t.Parallel()

	anthropicBody := []byte(`{
		"data":[{"id":"claude-opus-4"},{"id":"claude-sonnet-4"}],
		"has_more":true,
		"last_id":"claude-sonnet-4"
	}`)
	anthropic, err := parseAnthropicPage(anthropicBody)
	require.NoError(t, err, "parseAnthropicPage error: %v", err)
	require.False(t, !anthropic.hasMore || anthropic.cursor != "claude-sonnet-4", "unexpected anthropic meta: %+v", anthropic)
	require.Falsef(t, len(anthropic.models) != 2, "anthropic models=%v", anthropic.models)

	geminiBody := []byte(`{
		"models":[{"name":"models/gemini-2.5-pro","supportedGenerationMethods":["generateContent"]},{"name":"models/embedding-001","supportedGenerationMethods":["embedContent"]}],
		"nextPageToken":"page-2"
	}`)
	gemini, gErr := parseGeminiPage(geminiBody)
	require.NoError(t, gErr, "parseGeminiPage error: %v", gErr)
	require.False(t, !gemini.hasMore || gemini.cursor != "page-2", "unexpected gemini meta: %+v", gemini)
	require.Falsef(t, len(gemini.models) != 1 || gemini.models[0] != "gemini-2.5-pro", "gemini models=%v", gemini.models)
}

func TestDiscoveryVendorPathsAndQueries(t *testing.T) {
	for _, tt := range []struct{ base, want string }{
		{"https://dashscope.aliyuncs.com/apps/anthropic/v1/messages", "https://dashscope.aliyuncs.com/compatible-mode/v1/models"},
		{"https://open.bigmodel.cn/api/anthropic/v1/messages", "https://open.bigmodel.cn/api/paas/v4/models"},
		{"https://api.ppio.com/anthropic", "https://api.ppio.com/openai/v1/models"},
		{"https://api.lkeap.cloud.tencent.com/plan/anthropic", "https://api.lkeap.cloud.tencent.com/plan/v3/models"},
		{"https://api.deepseek.com/anthropic/v1/messages", "https://api.deepseek.com/models"},
		{"https://ai-gateway.vercel.sh/claude-code", "https://ai-gateway.vercel.sh/coding-agent/v1/models"},
	} {
		attempts, err := discoveryAttempts("claude", tt.base)
		require.NoError(t, err)
		require.Equal(t, tt.want, attempts[0].URL)
		require.Equal(t, "bearer", attempts[0].AuthStyle)
	}
	attempts, err := discoveryAttempts("claude", "https://api.moonshot.cn/anthropic/v1/messages")
	require.NoError(t, err)
	require.Equal(t, "https://api.moonshot.cn/v1/models?limit=1000", attempts[1].URL)
	attempts, err = discoveryAttempts("gemini", "https://example.test/v1beta/models/gemini-test:generateContent")
	require.NoError(t, err)
	require.Equal(t, "https://example.test/v1beta/models?pageSize=100", attempts[0].URL)
	attempts, err = discoveryAttempts("responses", "https://example.test/api/v1/responses?tenant=test")
	require.NoError(t, err)
	require.Equal(t, "https://example.test/api/v1/models?tenant=test", attempts[0].URL)
}

func TestCatalogIDsAndErrorEnvelopes(t *testing.T) {
	ids, err := parseModelsFlexible([]byte(`{"models":[{"slug":"glm-test","id":"other","name":"Label","description":"note"},{"slug":"glm-next","display_name":"Label"}]}`))
	require.NoError(t, err)
	require.Equal(t, []string{"glm-next", "glm-test"}, ids)
	for _, body := range []string{`{"error":{"message":"invalid token"}}`, `{"message":"not available"}`, `{"success":false,"data":[]} `, `{"data":[{"description":"not a model"}]}`} {
		_, err := parseModelsFlexible([]byte(body))
		require.Error(t, err)
		_, err = parseAnthropicPage([]byte(body))
		require.Error(t, err)
	}
}

func TestDiscoverySwitchesAddressOnServerFailure(t *testing.T) {
	cm := newTestConfigManager(t, config.Config{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/down/v1/models":
			w.WriteHeader(http.StatusBadGateway)
		case "/up/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"found"}]}`))
		default:
			t.Errorf("意外路径 %s", r.URL.Path)
		}
	}))
	defer server.Close()
	upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: "openai", ProxyMode: "direct", BaseURLs: []string{server.URL + "/down", server.URL + "/up"}}}
	result, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
	require.NoError(t, err)
	require.Equal(t, []string{"found"}, modelIDs(result.Data))
}

func TestDiscoverUpstreamModels_AppliesChannelAndGlobalClientDisguise(t *testing.T) {
	cm := newTestConfigManager(t, config.Config{
		ClientDisguiseByProtocol: map[string]string{
			"messages":  config.ClientDisguiseClaudeCode,
			"responses": config.ClientDisguiseCodex,
		},
	})

	t.Run("explicit codex disguise", func(t *testing.T) {
		var gotUA, gotOriginator string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUA = r.Header.Get("User-Agent")
			gotOriginator = r.Header.Get("originator")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5"}]}`))
		}))
		defer server.Close()

		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
			ServiceType: "responses", BaseURL: server.URL, ProxyMode: "direct", ClientIdentityMode: config.ClientIdentityCodex,
		}}
		result, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
		require.NoError(t, err)
		require.Equal(t, []string{"gpt-5"}, modelIDs(result.Data))
		require.True(t, strings.HasPrefix(gotUA, "codex_cli_rs/"), "unexpected UA: %q", gotUA)
		require.Equal(t, "codex_cli_rs", gotOriginator)
	})

	t.Run("inherit global protocol disguise", func(t *testing.T) {
		var gotUA, gotApp string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUA = r.Header.Get("User-Agent")
			gotApp = r.Header.Get("X-App")
			_, _ = w.Write([]byte(`{"data":[{"id":"claude-sonnet-4"}]}`))
		}))
		defer server.Close()

		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
			ServiceType: "claude", BaseURL: server.URL, ProxyMode: "direct", ClientIdentityMode: config.ClientIdentityInherit,
		}}
		result, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
		require.NoError(t, err)
		require.Equal(t, []string{"claude-sonnet-4"}, modelIDs(result.Data))
		require.True(t, strings.HasPrefix(gotUA, "claude-cli/"), "unexpected UA: %q", gotUA)
		require.Equal(t, "cli", gotApp)
	})

	t.Run("explicit api mode falls back to api-proxy", func(t *testing.T) {
		var gotUA string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUA = r.Header.Get("User-Agent")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5"}]}`))
		}))
		defer server.Close()

		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{
			ServiceType: "responses", BaseURL: server.URL, ProxyMode: "direct", ClientIdentityMode: config.ClientIdentityAPI,
		}}
		_, err := DiscoverUpstreamModels(context.Background(), cm, upstream, "fixture-key")
		require.NoError(t, err)
		require.Equal(t, "api-proxy", gotUA)
	})
}
