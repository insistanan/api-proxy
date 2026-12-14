package proxycore

import (
	"net/http"
	"strings"
	"testing"

	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/infra/upstreamreq"
)

func BenchmarkUpstreamInferenceModes(b *testing.B) {
	for _, tc := range []struct {
		name, fast, persistent string
	}{
		{"inherit", "inherit", "inherit"},
		{"fast", "on", "inherit"},
		{"persistent", "inherit", "on"},
		{"both", "on", "on"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			body := []byte(`{"model":"m","input":"` + strings.Repeat("history ", 65536) + `","reasoning":{"effort":"high"},"tools":[{"type":"function","name":"clock"}]}`)
			up := &config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ServiceType: "responses"}, UpstreamReasoning: config.UpstreamReasoning{GPTFastMode: tc.fast, PersistentMode: tc.persistent}}
			req, err := http.NewRequest(http.MethodPost, "https://example.test/v1/responses", nil)
			if err != nil {
				b.Fatal(err)
			}
			upstreamreq.SetReplayableBody(req, body)
			original := req.Body
			b.ReportAllocs()
			for b.Loop() {
				req.Body = original
				if err := applyUpstreamInferenceModes(req, up); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
