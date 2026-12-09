package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGeminiDisguise_DefaultAndPreserveExplicitChoice(t *testing.T) {
	candidate := Config{}
	require.True(t, normalizeClientDisguiseIn(&candidate))
	require.Equal(t, ClientDisguiseAntigravity, candidate.ClientDisguiseIdentity("gemini"))
	candidate.ClientDisguiseByProtocol["gemini"] = ClientDisguiseOff
	normalizeClientDisguiseIn(&candidate)
	require.Equal(t, ClientDisguiseOff, candidate.ClientDisguiseIdentity("gemini"))
}
