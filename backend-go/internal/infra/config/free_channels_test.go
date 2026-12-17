package config

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/mar0ls/go-sysproxy"
	"github.com/stretchr/testify/require"
)

func TestKiloOrder_SharedAcrossProtocolsAndRefresh(t *testing.T) {
	cm := newTransactionTestManager(t, "chat")
	network := NetworkSettings{UpstreamProxyEnabled: true, UpstreamProxyURL: "http://proxy.example.org:8080"}
	require.NoError(t, cm.PatchSettings(SettingsPatch{Network: &network}))
	require.NoError(t, cm.EnsureFreeChannels())
	original := []string{"a", "b", "c"}
	require.NoError(t, cm.SetKiloModels(original, "2026-01-01T00:00:00Z"))
	order := KiloOrderUpdate{ExpectedModels: original, Models: []string{"c", "a", "b"}}
	require.NoError(t, cm.UpdateKiloSettings(nil, nil, &order))
	require.ErrorIs(t, cm.UpdateKiloSettings(nil, nil, &order), ErrConfigConflict)
	require.NoError(t, cm.SetKiloModels([]string{"a", "c", "d", "e"}, "2026-01-02T00:00:00Z"))
	want := []string{"c", "a", "d", "e"}
	raw, err := os.ReadFile(cm.configFile)
	require.NoError(t, err)
	var stored Config
	require.NoError(t, json.Unmarshal(raw, &stored))
	require.True(t, stored.FreeChannels.Kilo.ManualOrder)
	require.Equal(t, want, stored.FreeChannels.Kilo.Models)

	cfg := cm.GetConfig()
	for _, kind := range []string{"messages", "responses", "chat", "gemini"} {
		cs, err := cfg.channelSetFor(kind)
		require.NoError(t, err)
		var kilo *UpstreamConfig
		for i := range *cs.upstreams {
			upstream := &(*cs.upstreams)[i]
			if upstream.BuiltinProvider == "kilo" {
				kilo = upstream
			}
		}
		require.NotNil(t, kilo, kind)
		require.True(t, kilo.FreeModelManualOrder, kind)
		require.Equal(t, want, kilo.ModelMapping[FreeModelID], kind)
		proxy, err := cm.resolveUpstreamProxyURL(kilo, func(context.Context) (sysproxy.ProxyConfig, error) {
			return sysproxy.ProxyConfig{HTTPS: "http://system.example.org:8080"}, nil
		})
		require.NoError(t, err)
		require.Equal(t, "http://system.example.org:8080", proxy, kind)
	}
	proxy, err := cm.ResolveUpstreamProxyURL(&UpstreamConfig{})
	require.NoError(t, err)
	require.Equal(t, network.UpstreamProxyURL, proxy)
	reset := KiloOrderUpdate{ExpectedModels: want, ExpectedManualOrder: true, Models: want, Automatic: true}
	require.NoError(t, cm.UpdateKiloSettings(nil, nil, &reset))
	free, err := cm.GetFreeChannels()
	require.NoError(t, err)
	require.False(t, free.Kilo.ManualOrder)
	require.Equal(t, []string{"a", "c", "d", "e"}, free.Kilo.Models)
}

func TestKiloProxy_FollowsSystemAcrossRequests(t *testing.T) {
	cm := newTransactionTestManager(t, "chat")
	require.NoError(t, cm.UpdateNetworkSettings(NetworkSettings{UpstreamProxyURL: "http://gateway.example.org:8080"}))
	const proxy = "http://system.example.org:8080"
	const socks = "socks5://system.example.org:1080"
	readErr := errors.New("cannot read settings")
	for _, endpoint := range []string{KiloModelsURL, KiloChatURL} {
		upstream := &UpstreamConfig{UpstreamIdentity: UpstreamIdentity{BuiltinProvider: "kilo", BaseURL: endpoint}}
		for _, tc := range []struct {
			settings sysproxy.ProxyConfig
			err      error
			want     string
		}{
			{sysproxy.ProxyConfig{HTTPS: proxy, SOCKS: socks}, nil, proxy},
			{sysproxy.ProxyConfig{}, sysproxy.ErrProxyNotEnabled, ""},
			{sysproxy.ProxyConfig{SOCKS: socks}, nil, socks},
			{sysproxy.ProxyConfig{HTTPS: proxy, NoProxy: "localhost;*.kilo.ai"}, nil, ""},
			{sysproxy.ProxyConfig{}, sysproxy.ErrProxyNotSet, ""},
		} {
			got, err := cm.resolveUpstreamProxyURL(upstream, func(context.Context) (sysproxy.ProxyConfig, error) {
				return tc.settings, tc.err
			})
			require.NoError(t, err)
			require.Equal(t, tc.want, got, endpoint)
		}
		_, err := cm.resolveUpstreamProxyURL(upstream, func(context.Context) (sysproxy.ProxyConfig, error) {
			return sysproxy.ProxyConfig{}, readErr
		})
		require.ErrorIs(t, err, readErr)
	}
}

func TestKiloOrder_RejectsMembershipChangesAtomically(t *testing.T) {
	cm := newTransactionTestManager(t, "chat")
	require.NoError(t, cm.EnsureFreeChannels())
	original := []string{"a", "b"}
	require.NoError(t, cm.SetKiloModels(original, "2026-01-01T00:00:00Z"))
	disabled := false
	for _, models := range [][]string{{"a"}, {"a", "a"}, {"a", "paid"}, {"a", "b", "c"}} {
		order := KiloOrderUpdate{ExpectedModels: original, Models: models}
		err := cm.UpdateKiloSettings(&disabled, nil, &order)
		require.True(t, IsConfigError(err))
		free, err := cm.GetFreeChannels()
		require.NoError(t, err)
		require.True(t, free.Kilo.Enabled)
		require.False(t, free.Kilo.ManualOrder)
		require.Equal(t, original, free.Kilo.Models)
	}
}
