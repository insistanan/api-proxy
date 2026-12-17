package proxycore

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/availability"
	"insistanan/api-proxy/internal/infra/config"
)

func TestRankFreeModels_RespectsSharedOrderAndAvailability(t *testing.T) {
	now := time.Unix(1700000000, 0)
	upstream := &config.UpstreamConfig{}
	upstream.ID = "builtin-kilo-chat"
	upstream.ModelMapping = map[string][]string{
		config.FreeModelID: {"cooling", config.KiloAutoModelID, "unknown", "unsupported", "healthy"},
	}
	candidate := upstream.RequestIdentity("").Fingerprint()
	samples := []availability.Aggregate{
		{Model: "cooling", Outcome: availability.RateLimited, Reason: availability.ModelCapacity, CooldownUntil: now.Add(time.Minute).UnixMilli()},
		{Model: "unsupported", Outcome: availability.Unsupported},
		{Model: "healthy", Outcome: availability.Success, Count: 10, Recent: 10},
	}
	for i := range samples {
		samples[i].ChannelID = upstream.ID
		samples[i].CandidateID = candidate
		samples[i].LastSeen = now.UnixMilli()
	}
	for _, tc := range []struct {
		manual    bool
		requested string
		want      []string
	}{
		{false, "free", []string{"healthy", "unknown", config.KiloAutoModelID}},
		{true, "free", []string{config.KiloAutoModelID, "unknown", "healthy"}},
		{true, "free/healthy", []string{"healthy", config.KiloAutoModelID, "unknown"}},
		{true, "free/cooling", []string{config.KiloAutoModelID, "unknown", "healthy"}},
		{true, "free/unsupported", []string{"unsupported", config.KiloAutoModelID, "unknown", "healthy"}},
	} {
		upstream.FreeModelManualOrder = tc.manual
		var got []string
		for _, entry := range rankFreeModels(upstream, tc.requested, samples, now) {
			got = append(got, entry.model)
		}
		require.Equal(t, tc.want, got, "manual=%v requested=%s", tc.manual, tc.requested)
	}
}

func BenchmarkRankFreeModels(b *testing.B) {
	upstream := &config.UpstreamConfig{}
	upstream.ModelMapping = map[string][]string{config.FreeModelID: {config.KiloAutoModelID, "a", "b", "c", "d"}}
	now := time.Unix(1700000000, 0)
	for _, mode := range []string{"automatic", "manual"} {
		b.Run(mode, func(b *testing.B) {
			upstream.FreeModelManualOrder = mode == "manual"
			b.ReportAllocs()
			for b.Loop() {
				rankFreeModels(upstream, config.FreeModelID, nil, now)
			}
		})
	}
}
