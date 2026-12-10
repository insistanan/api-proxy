package metrics

import (
	"testing"

	"insistanan/api-proxy/internal/protocol/types"
)

func BenchmarkMetricRequestOutcome(b *testing.B) {
	for _, connected := range []bool{false, true} {
		name := "direct"
		if connected {
			name = "connected"
		}
		b.Run(name, func(b *testing.B) {
			m := NewMetricsManager()
			b.Cleanup(m.Stop)
			b.ReportAllocs()
			usage := &types.Usage{InputTokens: 1200, OutputTokens: 180}
			for b.Loop() {
				if connected {
					id := m.RecordRequestConnected("https://example.invalid/v1", "test-key", 1, "example-model")
					m.RecordRequestFinalizeSuccess("https://example.invalid/v1", "test-key", 1, id, usage)
				} else {
					m.RecordSuccessWithUsage("https://example.invalid/v1", "test-key", 1, usage)
				}
			}
		})
	}
}
