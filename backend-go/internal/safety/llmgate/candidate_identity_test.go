package llmgate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"insistanan/api-proxy/internal/infra/config"

	"github.com/stretchr/testify/require"
)

func TestCall_KeyFailuresAreScopedToCurrentURL(t *testing.T) {
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "{") // 读取失败后推进到备用 URL。
	}))
	t.Cleanup(first.Close)
	keys := make(chan string, 1)
	second := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"test","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`)
	}))
	t.Cleanup(second.Close)
	manager, sch := newGateTestEnv(t)
	upstream := config.UpstreamConfig{
		UpstreamIdentity:     config.UpstreamIdentity{ID: "multi-url", Name: "multi-url", BaseURL: first.URL, BaseURLs: []string{first.URL, second.URL}, ServiceType: "openai", APIKeys: []string{"first-key", "second-key"}},
		UpstreamModelRouting: config.UpstreamModelRouting{DefaultModel: "test-model"},
	}
	if _, err := manager.AddChannel("messages", upstream); err != nil {
		t.Fatal(err)
	}
	manager.MarkKeyAsFailed(&upstream, "first-key", "test")
	caller := &Caller{EnvConfig: config.DefaultEnvConfig(), CfgManager: manager, ChannelScheduler: sch}
	result, err := caller.Call(context.Background(), "multi-url", Prompt{Messages: []PromptMessage{{Role: "user", Content: "hello"}}})
	require.NoError(t, err)
	require.False(t, result.Text != "ok", "备用地址未完成请求: %+v", result)
	if got := <-keys; got != "Bearer first-key" {
		t.Fatalf("备用 URL 错用了主 URL 的 Key 失败记录: %q", got)
	}
}
