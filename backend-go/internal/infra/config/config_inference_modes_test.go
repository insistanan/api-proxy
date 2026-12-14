package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInferenceModes_ValidateDestination(t *testing.T) {
	for _, tc := range []struct {
		kind, service string
		modes         UpstreamReasoning
	}{
		{"messages", "claude", UpstreamReasoning{GPTFastMode: "on"}},
		{"responses", "claude", UpstreamReasoning{PersistentMode: "off"}},
		{"messages", "responses", UpstreamReasoning{ClaudeFastMode: "on"}},
		{"images", "responses", UpstreamReasoning{GPTFastMode: "on"}},
		{"chat", "openai", UpstreamReasoning{GPTFastMode: "on"}},
		{"gemini", "gemini", UpstreamReasoning{ClaudeFastMode: "on"}},
		{"responses", "responses", UpstreamReasoning{PersistentMode: "invalid"}},
	} {
		up := &UpstreamConfig{UpstreamIdentity: UpstreamIdentity{ServiceType: tc.service}, UpstreamReasoning: tc.modes}
		require.Error(t, validateChannelProtocol(tc.kind, up))
	}
}

func TestInferenceModes_UpdateAndChangeDestination(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	manager, err := NewConfigManager(path)
	require.NoError(t, err)
	defer manager.Close()
	index, err := manager.AddChannel("messages", UpstreamConfig{
		UpstreamIdentity:  UpstreamIdentity{Name: "mode", BaseURL: "https://example.test", ServiceType: "responses", APIKeys: []string{"fixture"}},
		UpstreamReasoning: UpstreamReasoning{GPTFastMode: "on", PersistentMode: "off"},
	})
	require.NoError(t, err)
	read := func(m *ConfigManager) ChannelDTO {
		t.Helper()
		channels, _, err := m.GetChannelConfig("messages")
		require.NoError(t, err)
		return ChannelToDTO(&channels[index.Index], index.Index)
	}
	reopened, err := NewConfigManager(path)
	require.NoError(t, err)
	defer reopened.Close()
	before := read(reopened)
	require.Equal(t, "on", before.GPTFastMode)
	require.Equal(t, "off", before.PersistentMode)
	inherit, on, claude := "inherit", "on", "claude"
	_, err = manager.UpdateChannel("messages", index.Index, UpstreamUpdate{UpstreamUpdateReasoning: UpstreamUpdateReasoning{ClaudeFastMode: &on}})
	require.Error(t, err)
	require.Equal(t, "on", read(manager).GPTFastMode)
	require.Empty(t, read(manager).ClaudeFastMode)
	_, err = manager.UpdateChannel("messages", index.Index, UpstreamUpdate{UpstreamUpdateReasoning: UpstreamUpdateReasoning{GPTFastMode: &inherit}})
	require.NoError(t, err)
	require.Equal(t, "inherit", read(manager).GPTFastMode)
	require.Equal(t, "off", read(manager).PersistentMode)
	_, err = manager.UpdateChannel("messages", index.Index, UpstreamUpdate{
		UpstreamUpdateIdentity:  UpstreamUpdateIdentity{ServiceType: &claude},
		UpstreamUpdateReasoning: UpstreamUpdateReasoning{ClaudeFastMode: &on},
	})
	require.NoError(t, err)
	after := read(manager)
	require.Empty(t, after.GPTFastMode)
	require.Empty(t, after.PersistentMode)
	require.Equal(t, "on", after.ClaudeFastMode)
}
