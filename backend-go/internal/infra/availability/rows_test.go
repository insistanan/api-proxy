package availability

import (
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
)

func TestRankRows_PrefersRecentThenRateSampleCountAndLastSeen(t *testing.T) {
	upstreams := []config.UpstreamConfig{
		{UpstreamIdentity: config.UpstreamIdentity{ID: "active"}},
		{UpstreamIdentity: config.UpstreamIdentity{ID: "paused"}, UpstreamScheduling: config.UpstreamScheduling{Status: config.ChannelStatusSuspended}},
		{UpstreamIdentity: config.UpstreamIdentity{ID: "excluded"}, UpstreamScheduling: config.UpstreamScheduling{ExcludeFromConversation: true}},
	}
	rows := []Row{
		{ChannelID: "active", Model: "day-only", Counts: Counts{Success: 100}},
		{ChannelID: "active", Model: "recent-low-rate", Counts: Counts{Success: 1, Failure: 1}, Recent: Counts{Success: 1, Failure: 1}},
		{ChannelID: "active", Model: "recent-low-samples", Counts: Counts{Success: 2}, Recent: Counts{Success: 2}},
		{ChannelID: "active", Model: "recent-older", LastSeen: 1, Counts: Counts{Success: 3}, Recent: Counts{Success: 3}},
		{ChannelID: "active", Model: "recent-best", LastSeen: 2, Counts: Counts{Success: 3}, Recent: Counts{Success: 3}},
		{ChannelID: "paused", Model: "paused", Counts: Counts{Success: 1000}},
		{ChannelID: "excluded", Model: "excluded", Counts: Counts{Success: 1000}},
		{ChannelID: "gone", Model: "gone", Counts: Counts{Success: 1000}},
		{ChannelID: "active", Model: "no-samples"},
	}
	ranked := RankRows(upstreams, rows)
	models := make([]string, len(ranked))
	for i, row := range ranked {
		models[i] = row.Model
	}
	require.Equal(t, []string{"recent-best", "recent-older", "recent-low-samples", "recent-low-rate", "day-only"}, models)
}
