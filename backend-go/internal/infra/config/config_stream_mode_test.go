package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChannelStreamMode_ValidationAndResolution(t *testing.T) {
	for _, kind := range []string{"messages", "responses", "chat", "gemini"} {
		for _, mode := range []string{"", "inherit", "stream", "non_stream"} {
			up := &UpstreamConfig{UpstreamIdentity: UpstreamIdentity{StreamMode: mode}}
			require.NoError(t, validateChannelStreamMode(kind, up))
			for _, requested := range []bool{false, true} {
				want := requested
				if mode == "stream" {
					want = true
				}
				if mode == "non_stream" {
					want = false
				}
				require.Equal(t, want, up.ResolveStreamMode(requested))
			}
		}
	}
	for _, kind := range []string{"images", "embeddings", "decisions"} {
		require.Error(t, validateChannelStreamMode(kind, &UpstreamConfig{UpstreamIdentity: UpstreamIdentity{StreamMode: "stream"}}))
	}
	require.Error(t, validateChannelStreamMode("messages", &UpstreamConfig{UpstreamIdentity: UpstreamIdentity{StreamMode: "invalid"}}))
}

func TestChannelStreamMode_PersistsAndCanBeCleared(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	manager, err := NewConfigManager(path)
	require.NoError(t, err)
	defer manager.Close()
	index, err := manager.AddChannel("messages", UpstreamConfig{UpstreamIdentity: UpstreamIdentity{Name: "stream", BaseURL: "https://example.test", ServiceType: "claude", APIKeys: []string{"test-key"}, StreamMode: "non_stream"}})
	require.NoError(t, err)
	// 重新读取磁盘，验证保存字段而不只验证内存赋值。
	reopened, err := NewConfigManager(path)
	require.NoError(t, err)
	defer reopened.Close()
	channels, _, err := reopened.GetChannelConfig("messages")
	require.NoError(t, err)
	require.Equal(t, "non_stream", channels[index.Index].StreamMode)
	mode := "inherit"
	_, err = manager.UpdateChannel("messages", index.Index, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{StreamMode: &mode}})
	require.NoError(t, err)
	channels, _, err = manager.GetChannelConfig("messages")
	require.NoError(t, err)
	require.Equal(t, "inherit", channels[index.Index].StreamMode)
	mode = "invalid"
	_, err = manager.UpdateChannel("messages", index.Index, UpstreamUpdate{UpstreamUpdateIdentity: UpstreamUpdateIdentity{StreamMode: &mode}})
	require.Error(t, err)
	channels, _, err = manager.GetChannelConfig("messages")
	require.NoError(t, err)
	require.Equal(t, "inherit", channels[index.Index].StreamMode)
}
