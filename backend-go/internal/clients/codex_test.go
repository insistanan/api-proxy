package clients

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/stretchr/testify/require"
)

func setupCodexTestHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)

	prevFetch := fetchCodexBuiltinCatalog
	codexBuiltinMu.Lock()
	prevCache := codexBuiltinCache
	prevAt := codexBuiltinAt
	codexBuiltinCache = nil
	codexBuiltinAt = time.Time{}
	codexBuiltinMu.Unlock()

	fetchCodexBuiltinCatalog = func(context.Context) (*codexBuiltinCatalog, error) {
		return &codexBuiltinCatalog{index: map[string]json.RawMessage{}}, nil
	}
	t.Cleanup(func() {
		fetchCodexBuiltinCatalog = prevFetch
		codexBuiltinMu.Lock()
		codexBuiltinCache = prevCache
		codexBuiltinAt = prevAt
		codexBuiltinMu.Unlock()
	})
	return dir
}

func readCodexTOMLForTest(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, toml.Unmarshal(raw, &doc))
	return doc
}

func readCodexJSONForTest(t *testing.T, path string) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	return doc
}

func TestCodexSettings_CreateNewProviderAndActivate(t *testing.T) {
	dir := setupCodexTestHome(t)
	configPath := filepath.Join(dir, "config.toml")
	authPath := filepath.Join(dir, "auth.json")
	require.NoError(t, os.WriteFile(configPath, []byte("[tui]\nscreen_reader_detection_done = true\n"), 0600))

	loaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)
	require.Empty(t, loaded.ActiveProvider)

	_, _, err = SaveCodexSettings(SaveCodexSettingsRequest{
		Revision:     loaded.Revision,
		Provider:     "local",
		BaseURL:      "http://localhost:8996/v1",
		APIKeyAction: "replace",
		APIKey:       "sk-proxy-key",
		SetActive:    true,
	})
	require.NoError(t, err)

	doc := readCodexTOMLForTest(t, configPath)
	require.Equal(t, "local", doc["model_provider"])
	tui, ok := doc["tui"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, true, tui["screen_reader_detection_done"])

	providers, ok := doc["model_providers"].(map[string]any)
	require.True(t, ok)
	local, ok := providers["local"].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "local", local["name"])
	require.Equal(t, "http://localhost:8996/v1", local["base_url"])
	require.Equal(t, "responses", local["wire_api"])
	require.Equal(t, true, local["requires_openai_auth"])

	auth := readCodexJSONForTest(t, authPath)
	require.Equal(t, "apikey", auth["auth_mode"])
	require.Equal(t, "sk-proxy-key", auth["OPENAI_API_KEY"])
}

func TestCodexSettings_RejectReservedProviders(t *testing.T) {
	setupCodexTestHome(t)
	loaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)

	for _, id := range []string{"openai", "ollama", "lmstudio"} {
		t.Run(id, func(t *testing.T) {
			_, _, saveErr := SaveCodexSettings(SaveCodexSettingsRequest{
				Revision:     loaded.Revision,
				Provider:     id,
				BaseURL:      "http://localhost:8996/v1",
				APIKeyAction: "keep",
				SetActive:    true,
			})
			require.Error(t, saveErr)
			require.Contains(t, saveErr.Error(), "内置保留名称")
		})
	}
}

func TestCodexSettings_ExistingProviderPreservesCustomAuthAndActiveSwitch(t *testing.T) {
	dir := setupCodexTestHome(t)
	configPath := filepath.Join(dir, "config.toml")
	authPath := filepath.Join(dir, "auth.json")
	initial := `model_provider = "primary"

[model_providers.primary]
name = "Primary"
base_url = "http://127.0.0.1:8996/v1"
requires_openai_auth = true

[model_providers.custom]
name = "Custom Gateway"
base_url = "http://old.local/v1"
env_key = "CUSTOM_API_KEY"
`
	require.NoError(t, os.WriteFile(configPath, []byte(initial), 0600))

	loaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)

	_, _, err = SaveCodexSettings(SaveCodexSettingsRequest{
		Revision:     loaded.Revision,
		Provider:     "custom",
		BaseURL:      "http://new.local/v1",
		APIKeyAction: "keep",
		SetActive:    false,
	})
	require.NoError(t, err)

	doc := readCodexTOMLForTest(t, configPath)
	require.Equal(t, "primary", doc["model_provider"])
	providers := doc["model_providers"].(map[string]any)
	custom := providers["custom"].(map[string]any)
	require.Equal(t, "Custom Gateway", custom["name"])
	require.Equal(t, "http://new.local/v1", custom["base_url"])
	require.Equal(t, "CUSTOM_API_KEY", custom["env_key"])
	require.NotContains(t, custom, "requires_openai_auth")
	_, statErr := os.Stat(authPath)
	require.ErrorIs(t, statErr, os.ErrNotExist)

	loaded, err = GetCodexSettings(context.Background())
	require.NoError(t, err)
	_, _, err = SaveCodexSettings(SaveCodexSettingsRequest{
		Revision:     loaded.Revision,
		Provider:     "custom",
		BaseURL:      "http://new.local/v1",
		APIKeyAction: "keep",
		SetActive:    true,
	})
	require.NoError(t, err)

	doc = readCodexTOMLForTest(t, configPath)
	require.Equal(t, "custom", doc["model_provider"])
}

func TestCodexSettings_RepairsLegacyProviderAndSyncsAuthMode(t *testing.T) {
	dir := setupCodexTestHome(t)
	configPath := filepath.Join(dir, "config.toml")
	authPath := filepath.Join(dir, "auth.json")
	require.NoError(t, os.WriteFile(configPath, []byte("[model_providers.local]\nbase_url = \"http://old/v1\"\n"), 0600))
	require.NoError(t, os.WriteFile(authPath, []byte(`{"auth_mode":"chatgpt","OPENAI_API_KEY":"old-key"}`+"\n"), 0600))

	loaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)

	_, _, err = SaveCodexSettings(SaveCodexSettingsRequest{
		Revision:     loaded.Revision,
		Provider:     "local",
		BaseURL:      "http://localhost:8996/v1",
		APIKeyAction: "replace",
		APIKey:       "new-key",
		SetActive:    true,
	})
	require.NoError(t, err)

	doc := readCodexTOMLForTest(t, configPath)
	require.Equal(t, "local", doc["model_provider"])
	local := doc["model_providers"].(map[string]any)["local"].(map[string]any)
	require.Equal(t, "local", local["name"])
	require.Equal(t, "http://localhost:8996/v1", local["base_url"])
	require.Equal(t, true, local["requires_openai_auth"])

	auth := readCodexJSONForTest(t, authPath)
	require.Equal(t, "apikey", auth["auth_mode"])
	require.Equal(t, "new-key", auth["OPENAI_API_KEY"])

	loaded, err = GetCodexSettings(context.Background())
	require.NoError(t, err)
	_, _, err = SaveCodexSettings(SaveCodexSettingsRequest{
		Revision:     loaded.Revision,
		Provider:     "local",
		BaseURL:      "http://localhost:8996/v1",
		APIKeyAction: "remove",
		SetActive:    true,
	})
	require.NoError(t, err)

	auth = readCodexJSONForTest(t, authPath)
	require.NotContains(t, auth, "OPENAI_API_KEY")
	require.NotContains(t, auth, "auth_mode")
}
