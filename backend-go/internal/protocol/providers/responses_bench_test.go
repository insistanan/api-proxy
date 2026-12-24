package providers

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"insistanan/api-proxy/internal/dialogue/session"
	"insistanan/api-proxy/internal/infra/config"
)

func BenchmarkResponsesProviderBuildRequest(b *testing.B) {
	body := []byte(`{"model":"gpt-5","stream":true,"instructions":"你是测试","input":[{"role":"user","content":[{"type":"input_text","text":"第一轮问题"}]},{"role":"assistant","content":[{"type":"output_text","text":"第一轮回答"}]},{"role":"user","content":[{"type":"input_text","text":"第二轮问题"}]}]}`)

	b.Run("native", func(b *testing.B) {
		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ServiceType: "responses"}}
		provider := &ResponsesProvider{}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := provider.BuildRequest(RequestInput{Ctx: context.Background(), Body: body, ConversationID: "bench"}, upstream, "sk-test"); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("converted", func(b *testing.B) {
		manager, err := session.NewPersistentSessionManager(filepath.Join(b.TempDir(), "responses.db"), time.Hour, 0, 0)
		if err != nil {
			b.Fatal(err)
		}
		b.Cleanup(manager.Stop)
		upstream := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{BaseURL: "https://upstream.example.com", ServiceType: "openai"}}
		provider := &ResponsesProvider{SessionManager: manager}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if _, err := provider.BuildRequest(RequestInput{Ctx: context.Background(), Body: body, ConversationID: "bench"}, upstream, "sk-test"); err != nil {
				b.Fatal(err)
			}
		}
	})
}
