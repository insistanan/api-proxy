package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGeminiDisguise_FixedToAntigravity(t *testing.T) {
	candidate := Config{ClientDisguiseByProtocol: map[string]string{"gemini": ClientDisguiseOff}}
	require.True(t, normalizeClientDisguiseIn(&candidate))
	require.Equal(t, ClientDisguiseAntigravity, candidate.ClientDisguiseByProtocol["gemini"])
	require.Equal(t, ClientDisguiseAntigravity, candidate.ClientDisguiseIdentity("gemini"))

	candidate = Config{}
	require.True(t, normalizeClientDisguiseIn(&candidate))
	require.Equal(t, ClientDisguiseAntigravity, candidate.ClientDisguiseIdentity("gemini"))
}
