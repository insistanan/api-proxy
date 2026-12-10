package proxycore

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/infra/config"
	"insistanan/api-proxy/internal/orchestration/scheduler"
)

func TestResolveRequestedUpstream_RejectsChangedChannelIdentity(t *testing.T) {
	manager, err := config.NewConfigManager(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, manager.Close()) })
	_, err = manager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "current", BaseURL: "https://example.com", APIKeys: []string{"fixture"}}})
	require.NoError(t, err)
	_, _, err = ResolveRequestedUpstream(manager, scheduler.ChannelKindMessages, 0, "old-channel")
	require.ErrorContains(t, err, "不再对应原渠道")
	selected, _, err := ResolveRequestedUpstream(manager, scheduler.ChannelKindMessages, 0, "current")
	require.NoError(t, err)
	require.Equal(t, "current", selected.ID)
}

func BenchmarkResolveRequestedUpstreamIdentity(b *testing.B) {
	manager, err := config.NewConfigManager(filepath.Join(b.TempDir(), "config.json"))
	require.NoError(b, err)
	b.Cleanup(func() { require.NoError(b, manager.Close()) })
	_, err = manager.AddChannel("messages", config.UpstreamConfig{UpstreamIdentity: config.UpstreamIdentity{ID: "current", BaseURL: "https://example.com", APIKeys: []string{"fixture"}}})
	require.NoError(b, err)
	for _, checkIdentity := range []bool{false, true} {
		name := "index_only"
		if checkIdentity {
			name = "stable_identity"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if checkIdentity {
					_, _, err = ResolveRequestedUpstream(manager, scheduler.ChannelKindMessages, 0, "current")
				} else {
					_, _, err = ResolveRequestedUpstream(manager, scheduler.ChannelKindMessages, 0)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
