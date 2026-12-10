package upstreamreq

import (
	"net/http"
	"testing"
)

func BenchmarkHeaderPreparation(b *testing.B) {
	benchmarkHeaderPreparation(b, PrepareUpstreamHeadersFromHeader, ApplyClaudeCodeDisguise)
}

func benchmarkHeaderPreparation(b *testing.B, prepare func(http.Header, string) http.Header, disguise func(http.Header, bool)) {
	for _, agent := range []string{"proxy-client/1.0", "claude-cli/2.1.238 (external, cli)"} {
		b.Run(agent, func(b *testing.B) {
			source := http.Header{
				"User-Agent":       {agent},
				"Content-Type":     {"application/json"},
				"Connection":       {"X-Hop-Only, keep-alive"},
				"X-Hop-Only":       {"private"},
				"X-Forwarded-For":  {"192.0.2.1"},
				"Anthropic-Beta":   {"custom-beta"},
				"X-Stainless-Lang": {"js"},
				"X-Stainless-Os":   {"Windows"},
				"X-Business-Trace": {"preserve"},
			}
			b.ReportAllocs()
			for b.Loop() {
				headers := prepare(source, "upstream.example")
				disguise(headers, true)
			}
		})
	}
}
