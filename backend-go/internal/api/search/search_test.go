package search

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/storage/logger"
	"insistanan/api-proxy/internal/storage/metrics"
)

func testManager(t *testing.T) (*config.ConfigManager, *gin.Engine) {
	t.Helper()
	cm, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cm.Close(); err != nil {
			t.Error(err)
		}
	})
	r := gin.New()
	Register(r.Group(""), &config.EnvConfig{ProxyAccessKey: "proxy-test"}, cm, nil)
	RegisterAdmin(r.Group("/api"), cm, nil)
	return cm, r
}

func invoke(t *testing.T, r *gin.Engine, ctx context.Context, path, body string, headers map[string]string, status int) string {
	t.Helper()
	req := httptest.NewRequestWithContext(ctx, "POST", path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer proxy-test")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != status {
		t.Fatalf("got %d, want %d: %s", rec.Code, status, rec.Body.String())
	}
	return rec.Body.String()
}

// 本地协议样例，不接触真实服务商或密钥。
func TestSearchGateway(t *testing.T) {
	cm, r := testManager(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkAuth := func(header, want string) {
			if r.Header.Get(header) != want {
				t.Errorf("unexpected %s for %s", header, r.URL.Path)
			}
		}
		var reply string
		switch r.URL.Path {
		case "/v1/tools/search":
			checkAuth("Authorization", "Bearer upstream-test")
			var b map[string]any
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				t.Error(err)
			}
			if b["query"] != "楼板" || b["count"] != float64(2) {
				t.Errorf("incorrect body: %v", b)
			}
			reply = `{"results":[{"url":"https://example.org","title":"资料","summary":"摘要","rerank_score":2}]}`
		case "/v1/tools/fetch":
			checkAuth("Authorization", "Bearer upstream-test")
			reply = `{"title":"资料","content":"阅读原文"}`
		case "/extract":
			checkAuth("Authorization", "Bearer upstream-test")
			reply = `{"results":[{"raw_content":"阅读原文"}]}`
		case "/contents":
			checkAuth("x-api-key", "upstream-test")
			reply = `{"results":[{"text":"阅读原文"}]}`
		case "/res/v1/web/search":
			checkAuth("X-Subscription-Token", "upstream-test")
			reply = `{"web":{"results":[{"url":"https://example.org","title":"资料","description":"摘要"}]}}`
		case "/search":
			if r.Method == "GET" {
				checkAuth("Authorization", "")
				if r.URL.Query().Get("q") == "429" {
					w.WriteHeader(429)
					return
				}
				if r.URL.Query().Get("format") != "json" {
					t.Error("missing format")
				}
				reply = `{"results":[{"url":"https://example.org","title":"资料","content":"摘要"}]}`
			} else {
				var b map[string]any
				if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
					t.Error(err)
				}
				switch {
				case b["max_results"] != nil:
					checkAuth("Authorization", "Bearer upstream-test")
					reply = `{"results":[{"url":"https://example.org","title":"资料","content":"摘要"}]}`
				case b["numResults"] != nil:
					checkAuth("x-api-key", "upstream-test")
					reply = `{"results":[{"url":"https://example.org","title":"资料","highlights":["摘要"]}]}`
				default:
					t.Error("unknown provider")
				}
			}
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
		if _, err := w.Write([]byte(reply)); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	s := cm.GetSearchSettings()
	if got := invoke(t, r, t.Context(), "/v1/search", `{"query":"楼板"}`, nil, 503); !strings.Contains(got, "unavailable") {
		t.Fatal(got)
	}
	for _, id := range []string{"deepseek", "exa", "tavily", "brave", "searxng"} {
		caps := []string{"search"}
		if id != "brave" && id != "searxng" {
			caps = append(caps, "read")
		}
		channel := config.SearchChannel{ID: id, Name: id, Enabled: true, Provider: id, URL: server.URL, Key: "upstream-test", Auth: "bearer", Note: "private-note", Capabilities: caps}
		switch id {
		case "exa":
			channel.Auth, channel.AuthName = "header", "x-api-key"
		case "brave":
			channel.Auth, channel.AuthName = "header", "X-Subscription-Token"
		case "searxng":
			channel.Auth, channel.Key = "none", ""
		}
		s.Channels = append(s.Channels, channel)
	}
	s.DefaultSearchID = "deepseek"
	s.DefaultReadID = "tavily"
	if err := cm.UpdateSearchSettings(s, cm.GetSearchSettings().Revision()); err != nil {
		t.Fatal(err)
	}
	body := invoke(t, r, t.Context(), "/v1/search", `{"operation":"capabilities"}`, nil, 200)
	if strings.Contains(body, "upstream-test") || strings.Contains(body, "private-note") || strings.Contains(body, server.URL) {
		t.Fatal("private settings exposed")
	}
	for _, c := range s.Channels {
		for _, path := range []string{"/v1/search", "/api/search/test"} {
			got := invoke(t, r, t.Context(), path, `{"operation":"search","query":"楼板","limit":2,"channelId":"`+c.ID+`"}`, nil, 200)
			if !strings.Contains(got, `"snippet":"摘要"`) {
				t.Error(got)
			}
		}
		if len(c.Capabilities) < 2 {
			continue
		}
		for _, path := range []string{"/v1/search/read", "/api/search/test"} {
			doc := invoke(t, r, t.Context(), path, `{"operation":"read","url":"https://example.org","maxChars":2,"channelId":"`+c.ID+`"}`, nil, 200)
			if !strings.Contains(doc, `"content":"阅读"`) || !strings.Contains(doc, `"truncated":true`) {
				t.Error(doc)
			}
		}
	}
	headers := map[string]string{"X-Search-Protocol": "deepseek", "X-Search-Channel": "deepseek"}
	native := invoke(t, r, t.Context(), "/v1/search", `{"query":"楼板","count":2}`, headers, 200)
	if !strings.Contains(native, "rerank_score") || strings.Contains(native, "provider") {
		t.Error(native)
	}
	invoke(t, r, t.Context(), "/v1/search/read", `{"url":"https://example.org"}`, headers, 200)
	invoke(t, r, t.Context(), "/v1/search", `{"query":"429","channelId":"searxng"}`, nil, 429)
	invoke(t, r, t.Context(), "/v1/search/read", `{"channelId":"brave","url":"https://example.org"}`, nil, 503)
	invoke(t, r, t.Context(), "/v1/search", `{"query":"Q","from":"2026-01-01","channelId":"brave"}`, nil, 400)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	invoke(t, r, ctx, "/v1/search", `{"query":"Q"}`, nil, 499)
}

// 本地 HTTP 服务分别模拟目标和不能转发的全局代理。
func TestSearchQuickTest_ChannelProxy(t *testing.T) {
	cm, r := testManager(t)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer proxy.Close()
	if err := cm.UpdateNetworkSettings(config.NetworkSettings{UpstreamProxyEnabled: true, UpstreamProxyURL: proxy.URL}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var reply string
		switch r.URL.Path {
		case "/search":
			if r.Header.Get("Authorization") != "Bearer test-key" {
				t.Error("missing Tavily authorization")
			}
			reply = `{"results":[]}`
		case "/contents":
			if r.Header.Get("x-api-key") != "test-key" {
				t.Error("missing Exa authorization")
			}
			reply = `{"results":[{"text":"正文"}]}`
		case "/find":
			if r.URL.Query().Get("q") != "资料" {
				t.Error("missing query")
			}
			reply = `{"data":["资料"],"private":"hidden"}`
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		if _, err := w.Write([]byte(reply)); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	s := cm.GetSearchSettings()
	revision := s.Revision()
	s.Channels = []config.SearchChannel{
		{ID: "t", Name: "T", Provider: "tavily", URL: server.URL, Enabled: true, Auth: "bearer", Key: "test-key", Capabilities: []string{"search"}, ProxyMode: "direct"},
		{ID: "e", Name: "E", Provider: "exa", URL: server.URL, Enabled: true, Auth: "header", AuthName: "x-api-key", Key: "test-key", Capabilities: []string{"read"}, ProxyMode: "direct"},
		{ID: "c", Name: "C", Provider: "custom", URL: server.URL, Enabled: true, Auth: "none", Capabilities: []string{"search"}, ProxyMode: "direct",
			Template: `{"version":1,"search":{"method":"GET","path":"/find","params":{"q":"{{query}}"},"response":{"mode":"raw","items":"data"}}}`},
	}
	if err := cm.UpdateSearchSettings(s, revision); err != nil {
		t.Fatal(err)
	}
	const query = `{"channelId":"t","operation":"search","query":"资料"}`
	for _, tc := range []struct{ body, want string }{
		{query, `"results":[]`},
		{`{"channelId":"e","operation":"read","url":"https://example.org"}`, `"content":"正文"`},
		{`{"channelId":"c","operation":"search","query":"资料"}`, `"raw":["资料"]`},
	} {
		got := invoke(t, r, t.Context(), "/api/search/test", tc.body, nil, 200)
		if !strings.Contains(got, tc.want) || strings.Contains(got, "hidden") {
			t.Error(got)
		}
	}
	invoke(t, r, t.Context(), "/v1/search", query, nil, 200)
	revision = s.Revision()
	s.Channels[0].ProxyMode = ""
	if err := cm.UpdateSearchSettings(s, revision); err != nil {
		t.Fatal(err)
	}
	got := invoke(t, r, t.Context(), "/api/search/test", query, nil, 502)
	if !strings.Contains(got, "通过代理") || !strings.Contains(got, "requestId") || strings.Contains(got, server.URL) {
		t.Error(got)
	}
	revision = s.Revision()
	s.Channels[0].URL = "http://search.invalid"
	s.Channels[0].ProxyMode = "custom"
	s.Channels[0].ProxyURL = server.URL
	if err := cm.UpdateSearchSettings(s, revision); err != nil {
		t.Fatal(err)
	}
	invoke(t, r, t.Context(), "/api/search/test", query, nil, 200)
}

func TestSearchLoggingAndActivity(t *testing.T) {
	dir := t.TempDir()
	cm, err := config.NewConfigManager(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := cm.Close(); err != nil {
			t.Error(err)
		}
	})
	logStore, err := logger.Open(filepath.Join(dir, "logs.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logStore.Close(); err != nil {
			t.Error(err)
		}
	})
	reqLogs := metrics.NewRequestLogStore(logStore)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["query"] == "fail" {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"url":"https://example.org","title":"标题","content":"摘要"}]}`))
	}))
	defer server.Close()

	s := cm.GetSearchSettings()
	revision := s.Revision()
	s.Channels = []config.SearchChannel{
		{ID: "tvly", Name: "tvly", Provider: "tavily", URL: server.URL, Enabled: true, Auth: "bearer", Key: "tvly-secret-key-1234", Capabilities: []string{"search"}},
	}
	if err := cm.UpdateSearchSettings(s, revision); err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	Register(r.Group(""), &config.EnvConfig{ProxyAccessKey: "proxy-test"}, cm, reqLogs)
	RegisterAdmin(r.Group("/api"), cm, reqLogs)

	invoke(t, r, t.Context(), "/v1/search", `{"channelId":"tvly","query":"ok"}`, nil, 200)
	invoke(t, r, t.Context(), "/v1/search", `{"channelId":"tvly","query":"fail"}`, nil, 502)
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	invoke(t, r, canceledCtx, "/v1/search", `{"channelId":"tvly","query":"ok"}`, nil, 499)

	if err := logStore.Flush(); err != nil {
		t.Fatal(err)
	}
	entries, _, err := reqLogs.ListPage(t.Context(), logger.RequestLogPageOptions{APIType: "search", Page: 1, PageSize: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d search log entries, want 3", len(entries))
	}
	statuses := map[string]int{}
	for _, entry := range entries {
		statuses[entry.Status]++
		if entry.BaseURL != server.URL {
			t.Errorf("unexpected baseUrl %q", entry.BaseURL)
		}
		if entry.KeyMask == "" || strings.Contains(entry.KeyMask, "secret") {
			t.Errorf("unexpected keyMask %q", entry.KeyMask)
		}
	}
	if statuses["completed"] != 1 || statuses["failed"] != 1 || statuses["cancelled"] != 1 {
		t.Fatalf("unexpected statuses: %+v", statuses)
	}

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/search/activity", nil))
	if rec.Code != 200 {
		t.Fatalf("activity status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Channels map[string]struct {
			Segments    []logger.SearchActivitySegment          `json:"segments"`
			TimeWindows map[string]logger.SearchTimeWindowStats `json:"timeWindows"`
		} `json:"channels"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	ch := payload.Channels["tvly"]
	if len(ch.Segments) != 150 {
		t.Fatalf("got %d segments, want 150", len(ch.Segments))
	}
	if w := ch.TimeWindows["15m"]; w.RequestCount != 3 || w.SuccessCount != 1 || w.FailureCount != 2 {
		t.Fatalf("unexpected 15m window: %+v", w)
	}
}
