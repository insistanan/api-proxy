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
		if r.Header.Get("Authorization") != "Bearer upstream-test" {
			t.Error("upstream auth")
		}
		var reply string
		switch r.URL.Path {
		case "/v1/tools/search":
			var b map[string]any
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
				t.Error(err)
			}
			if b["query"] != "楼板" || b["count"] != float64(2) {
				t.Errorf("incorrect body: %v", b)
			}
			reply = `{"results":[{"url":"https://example.org","title":"资料","summary":"摘要","rerank_score":2}]}`
		case "/v1/tools/fetch":
			reply = `{"title":"资料","content":"阅读原文"}`
		case "/extract":
			reply = `{"results":[{"raw_content":"阅读原文"}]}`
		case "/contents":
			reply = `{"results":[{"text":"阅读原文"}]}`
		case "/res/v1/web/search":
			reply = `{"web":{"results":[{"url":"https://example.org","title":"资料","description":"摘要"}]}}`
		case "/search":
			if r.Method == "GET" {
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
					reply = `{"results":[{"url":"https://example.org","title":"资料","content":"摘要"}]}`
				case b["numResults"] != nil:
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
		s.Channels = append(s.Channels, config.SearchChannel{ID: id, Name: id, Enabled: true, Provider: id, URL: server.URL, Key: "upstream-test", Auth: "bearer", Note: "private-note", Capabilities: caps})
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
		got := invoke(t, r, t.Context(), "/v1/search", `{"query":"楼板","limit":2,"channelId":"`+c.ID+`"}`, nil, 200)
		if !strings.Contains(got, `"snippet":"摘要"`) {
			t.Error(got)
		}
		if len(c.Capabilities) < 2 {
			continue
		}
		doc := invoke(t, r, t.Context(), "/v1/search/read", `{"url":"https://example.org","maxChars":2,"channelId":"`+c.ID+`"}`, nil, 200)
		if !strings.Contains(doc, `"content":"阅读"`) || !strings.Contains(doc, `"truncated":true`) {
			t.Error(doc)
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
