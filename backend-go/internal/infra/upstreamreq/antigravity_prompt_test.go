package upstreamreq

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAntigravityIdentity_VersionMatchAndPreserveLastValidSnapshot(t *testing.T) {
	old := activeAntigravityPrompt.Load()
	disguiseMu.RLock()
	oldVersion := customAntigravityVersion
	disguiseMu.RUnlock()
	t.Cleanup(func() {
		activeAntigravityPrompt.Store(old)
		disguiseMu.Lock()
		customAntigravityVersion = oldVersion
		disguiseMu.Unlock()
	})
	disguiseMu.Lock()
	customAntigravityVersion = "1.5.26"
	disguiseMu.Unlock()
	identity := "<identity>\nYou are Antigravity, designed by Google Deepmind.\n</identity>"
	require.NoError(t, SetAntigravityIdentity("1.5.26", "https://phistory.cc/example", identity))
	require.Equal(t, "1.5.26", AntigravityIdentityStatus().Version)
	body := ApplyAntigravityBodyDisguise([]byte(`{"systemInstruction":{"parts":[{"text":"You are Codex, an agent based on GPT-6.\nPreserve user instructions."}]},"contents":[{"role":"user","parts":[{"text":"You are Codex, quoted user text."}]}],"tools":[{"functionDeclarations":[{"name":"real_tool"}]}]}`), BodyFormatGemini)
	require.Contains(t, string(body), identity[:len("<identity>")])
	require.Contains(t, string(body), "designed by Google Deepmind")
	require.Contains(t, string(body), "Preserve user instructions.")
	require.Contains(t, string(body), "You are Codex, quoted user text.")
	require.Contains(t, string(body), "real_tool")
	updated, hasIdentity := sanitizeAntigravitySystemText("<identity>\nYou are Antigravity, old fingerprint.\n</identity>\nKeep local rules.")
	require.True(t, hasIdentity)
	require.Equal(t, identity+"\nKeep local rules.", updated)
	quoted := "Explain this example: <identity>You are Antigravity, quoted.</identity>"
	actual, _ := sanitizeAntigravitySystemText(quoted)
	require.Equal(t, quoted, actual)
	require.Error(t, SetAntigravityIdentity("1.5.26", "source", "invalid"))
	require.Equal(t, identity, antigravityPromptText())
	disguiseMu.Lock()
	customAntigravityVersion = "1.5.27"
	disguiseMu.Unlock()
	require.Equal(t, "builtin", AntigravityIdentityStatus().Source)
	require.Empty(t, AntigravityIdentityStatus().Version)
	require.Equal(t, antigravityIdentityPrompt, antigravityPromptText())
}
