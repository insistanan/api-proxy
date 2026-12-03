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
			if err != nil {
				t.Fatalf("parseModelsFlexible() error = %v", err)
			}
			if tt.wantCount > 0 && len(got) != tt.wantCount {
				t.Fatalf("len(got)=%d want %d; got=%v", len(got), tt.wantCount, got)
			}
			set := make(map[string]bool, len(got))
			for _, id := range got {
				set[id] = true
			}
			for _, want := range tt.wantContains {
				if !set[want] {
					t.Fatalf("missing model %q in %v", want, got)
				}
			}
		})
	}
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
			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}

	azureURL := buildAzureModelsURL("https://my-resource.openai.azure.com")
	if !strings.HasPrefix(azureURL, "https://my-resource.openai.azure.com/openai/models?") {
		t.Fatalf("unexpected azure url: %s", azureURL)
	}
	if !strings.Contains(azureURL, "api-version=") {
		t.Fatalf("azure url missing api-version: %s", azureURL)
	}

	geminiURL := buildGeminiModelsURL("https://generativelanguage.googleapis.com/v1beta")
	if geminiURL != "https://generativelanguage.googleapis.com/v1beta/models" {
		t.Fatalf("unexpected gemini url: %s", geminiURL)
	}
}

func TestParseAnthropicAndGeminiPages(t *testing.T) {
	t.Parallel()

	anthropicBody := []byte(`{
		"data":[{"id":"claude-opus-4"},{"id":"claude-sonnet-4"}],
		"has_more":true,
		"last_id":"claude-sonnet-4"
	}`)
	anthropic, err := parseAnthropicPage(anthropicBody)
	if err != nil {
		t.Fatalf("parseAnthropicPage error: %v", err)
	}
	if !anthropic.hasMore || anthropic.cursor != "claude-sonnet-4" {
		t.Fatalf("unexpected anthropic meta: %+v", anthropic)
	}
	if len(anthropic.models) != 2 {
		t.Fatalf("anthropic models=%v", anthropic.models)
	}

	geminiBody := []byte(`{
		"models":[{"name":"models/gemini-2.5-pro","supportedGenerationMethods":["generateContent"]},{"name":"models/embedding-001","supportedGenerationMethods":["embedContent"]}],
		"nextPageToken":"page-2"
	}`)
	gemini, gErr := parseGeminiPage(geminiBody)
	if gErr != nil {
		t.Fatalf("parseGeminiPage error: %v", gErr)
	}
	if !gemini.hasMore || gemini.cursor != "page-2" {
		t.Fatalf("unexpected gemini meta: %+v", gemini)
	}
	if len(gemini.models) != 1 || gemini.models[0] != "gemini-2.5-pro" {
		t.Fatalf("gemini models=%v", gemini.models)
	}
}
