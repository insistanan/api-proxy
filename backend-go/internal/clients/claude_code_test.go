package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/filetxn"
)

func readClaudeCodeJSONForTest(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var root map[string]any
	require.NoError(t, json.Unmarshal(raw, &root))
	return root
}

func TestClaudeCodeSettings_SkipLoginToggle(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	userPath := filepath.Join(dir, ".claude.json")
	require.NoError(t, os.WriteFile(userPath, []byte(`{"theme":"dark","numStartups":3,"hasCompletedOnboarding":false}`), 0600))

	loaded, err := GetClaudeCodeSettings()
	require.NoError(t, err)
	require.False(t, loaded.SkipLogin)

	_, err = SaveClaudeCodeSettings(SaveClaudeCodeSettingsRequest{
		Revision:         loaded.Revision,
		BaseURL:          "http://127.0.0.1:8996",
		CredentialKind:   "authToken",
		CredentialAction: "keep",
		SkipLogin:        true,
	})
	require.NoError(t, err)

	user := readClaudeCodeJSONForTest(t, userPath)
	require.Equal(t, true, user["hasCompletedOnboarding"])
	require.Equal(t, "dark", user["theme"])
	require.Equal(t, float64(3), user["numStartups"])
	require.FileExists(t, filepath.Join(dir, "settings.json"))

	loaded, err = GetClaudeCodeSettings()
	require.NoError(t, err)
	require.True(t, loaded.SkipLogin)

	_, err = SaveClaudeCodeSettings(SaveClaudeCodeSettingsRequest{
		Revision:         loaded.Revision,
		BaseURL:          "http://127.0.0.1:8996",
		CredentialKind:   "authToken",
		CredentialAction: "keep",
	})
	require.NoError(t, err)

	user = readClaudeCodeJSONForTest(t, userPath)
	require.NotContains(t, user, "hasCompletedOnboarding")
	require.Equal(t, "dark", user["theme"])
}

func TestClaudeCodeSettings_SkipLoginRevisionConflict(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	userPath := filepath.Join(dir, ".claude.json")
	require.NoError(t, os.WriteFile(userPath, []byte(`{}`), 0600))

	loaded, err := GetClaudeCodeSettings()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(userPath, []byte(`{"numStartups":1}`), 0600))

	_, err = SaveClaudeCodeSettings(SaveClaudeCodeSettingsRequest{
		Revision:         loaded.Revision,
		CredentialKind:   "authToken",
		CredentialAction: "keep",
		SkipLogin:        true,
	})
	require.ErrorIs(t, err, filetxn.ErrConflict)
	_, statErr := os.Stat(filepath.Join(dir, "settings.json"))
	require.ErrorIs(t, statErr, os.ErrNotExist)

	user := readClaudeCodeJSONForTest(t, userPath)
	require.NotContains(t, user, "hasCompletedOnboarding")
	require.Equal(t, float64(1), user["numStartups"])
}
