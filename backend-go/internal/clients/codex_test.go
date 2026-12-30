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

func TestCodexSettings_RuntimePrivacySettingsRoundTrip(t *testing.T) {
	dir := setupCodexTestHome(t)
	configPath := filepath.Join(dir, "config.toml")
	initial := "# user comment\nmodel_provider = \"local\"\n\n[model_providers.local]\nname = \"local\"\nbase_url = \"http://localhost:8996/v1\"\n\n[tui]\nscreen_reader_detection_done = true\n"
	require.NoError(t, os.WriteFile(configPath, []byte(initial), 0600))

	loaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, CodexRuntimeSettings{
		DaemonAutoStart:    true,
		StatsigGates:       true,
		AnalyticsEnabled:   true,
		FeedbackEnabled:    true,
		OtelEnabled:        true,
		UpdateCheckEnabled: true,
	}, loaded.Runtime)

	disabled := CodexRuntimeSettings{}
	_, _, err = SaveCodexSettings(SaveCodexSettingsRequest{
		Revision:     loaded.Revision,
		Provider:     "local",
		BaseURL:      "http://localhost:8996/v1",
		APIKeyAction: "keep",
		SetActive:    true,
		Runtime:      &disabled,
	})
	require.NoError(t, err)

	raw, err := os.ReadFile(configPath)
	require.NoError(t, err)
	require.Contains(t, string(raw), "# user comment")

	doc := readCodexTOMLForTest(t, configPath)
	require.Equal(t, false, doc["check_for_update_on_startup"])
	require.Equal(t, false, doc["analytics"].(map[string]any)["enabled"])
	require.Equal(t, false, doc["feedback"].(map[string]any)["enabled"])
	otel := doc["otel"].(map[string]any)
	require.Equal(t, "none", otel["exporter"])
	require.Equal(t, "none", otel["trace_exporter"])
	require.Equal(t, "none", otel["metrics_exporter"])
	require.Equal(t, false, otel["log_user_prompt"])
	features := doc["features"].(map[string]any)
	require.Equal(t, false, features["daemon_auto_start"])
	require.Equal(t, false, features["statsig_gates"])
	require.Equal(t, false, features["in_app_updates"])
	require.Equal(t, true, doc["tui"].(map[string]any)["screen_reader_detection_done"])

	reloaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, disabled, reloaded.Runtime)

	enabled := CodexRuntimeSettings{
		DaemonAutoStart:    true,
		StatsigGates:       true,
		AnalyticsEnabled:   true,
		FeedbackEnabled:    true,
		OtelEnabled:        true,
		UpdateCheckEnabled: true,
	}
	_, _, err = SaveCodexSettings(SaveCodexSettingsRequest{
		Revision:     reloaded.Revision,
		Provider:     "local",
		BaseURL:      "http://localhost:8996/v1",
		APIKeyAction: "keep",
		SetActive:    true,
		Runtime:      &enabled,
	})
	require.NoError(t, err)

	doc = readCodexTOMLForTest(t, configPath)
	require.Equal(t, true, doc["check_for_update_on_startup"])
	require.Equal(t, true, doc["analytics"].(map[string]any)["enabled"])
	require.Equal(t, true, doc["feedback"].(map[string]any)["enabled"])
	otel = doc["otel"].(map[string]any)
	require.NotContains(t, otel, "exporter")
	require.NotContains(t, otel, "trace_exporter")
	require.NotContains(t, otel, "metrics_exporter")
	require.NotContains(t, otel, "log_user_prompt")
	features = doc["features"].(map[string]any)
	require.Equal(t, true, features["daemon_auto_start"])
	require.Equal(t, true, features["statsig_gates"])
	require.Equal(t, true, features["in_app_updates"])

	finalLoaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, enabled, finalLoaded.Runtime)
}

func TestCodexSettings_SaveRuntimeWithoutProvider(t *testing.T) {
	dir := setupCodexTestHome(t)
	configPath := filepath.Join(dir, "config.toml")

	loaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)

	runtime := CodexRuntimeSettings{
		DaemonAutoStart:    false,
		StatsigGates:       false,
		AnalyticsEnabled:   false,
		FeedbackEnabled:    false,
		OtelEnabled:        false,
		UpdateCheckEnabled: false,
	}
	_, _, err = SaveCodexSettings(SaveCodexSettingsRequest{
		Revision:     loaded.Revision,
		Provider:     "local",
		BaseURL:      "",
		APIKeyAction: "keep",
		SetActive:    true,
		Runtime:      &runtime,
	})
	require.NoError(t, err)

	doc := readCodexTOMLForTest(t, configPath)
	require.NotContains(t, doc, "model_provider")
	require.NotContains(t, doc, "model_providers")
	require.Equal(t, false, doc["features"].(map[string]any)["daemon_auto_start"])
}

func TestCodexModelCatalog_CustomizeBuiltinBeforeCatalogExists(t *testing.T) {
	setupCodexTestHome(t)

	builtinEntryA := json.RawMessage(`{"slug":"gpt-5.6-sol","display_name":"GPT-5.6 Sol","description":"Builtin A","input_modalities":["text","image"],"context_window":272000,"max_context_window":872000,"default_reasoning_level":"medium","supported_reasoning_levels":[{"effort":"low","description":"Low"},{"effort":"medium","description":"Medium"},{"effort":"high","description":"High"}],"visibility":"list","priority":1,"model_messages":{"instructions_template":"builtin prompt"}}`)
	builtinEntryB := json.RawMessage(`{"slug":"gpt-5.6-luna","display_name":"GPT-5.6 Luna","description":"Builtin B","input_modalities":["text"],"context_window":272000,"max_context_window":272000,"default_reasoning_level":"low","supported_reasoning_levels":[{"effort":"low","description":"Low"},{"effort":"high","description":"High"}],"visibility":"list","priority":2,"model_messages":{"instructions_template":"builtin prompt"}}`)
	fetchCodexBuiltinCatalog = func(context.Context) (*codexBuiltinCatalog, error) {
		return &codexBuiltinCatalog{
			entries: []json.RawMessage{builtinEntryA, builtinEntryB},
			index: map[string]json.RawMessage{
				"gpt-5.6-sol":  builtinEntryA,
				"gpt-5.6-luna": builtinEntryB,
			},
		}, nil
	}

	loaded, err := GetCodexSettings(context.Background())
	require.NoError(t, err)
	require.Empty(t, loaded.CatalogModels)
	require.Len(t, loaded.BuiltinModels, 2)

	_, err = SaveCodexModelCatalog(context.Background(), SaveCodexModelCatalogRequest{
		Revision:              loaded.CatalogRevision,
		Action:                "upsert",
		Slug:                  "gpt-5.6-sol",
		DisplayName:           "Custom Sol",
		Description:           "Customized",
		SupportsImage:         true,
		SupportsFast:          true,
		ContextWindow:         500000,
		DefaultReasoningLevel: "high",
	})
	require.NoError(t, err)

	afterEdit, err := GetCodexSettings(context.Background())
	require.NoError(t, err)
	require.Len(t, afterEdit.CatalogModels, 2)
	viewsBySlug := map[string]CodexModelView{}
	for _, item := range afterEdit.CatalogModels {
		viewsBySlug[item.Slug] = item
	}
	require.True(t, viewsBySlug["gpt-5.6-sol"].Builtin)
	require.True(t, viewsBySlug["gpt-5.6-sol"].BuiltinModified)
	require.Equal(t, int64(500000), viewsBySlug["gpt-5.6-sol"].ContextWindow)
	require.Equal(t, "Custom Sol", viewsBySlug["gpt-5.6-sol"].DisplayName)
	require.True(t, viewsBySlug["gpt-5.6-luna"].Builtin)
	require.False(t, viewsBySlug["gpt-5.6-luna"].BuiltinModified)

	_, err = SaveCodexModelCatalog(context.Background(), SaveCodexModelCatalogRequest{
		Revision: afterEdit.CatalogRevision,
		Action:   "resetBuiltin",
		Slug:     "gpt-5.6-sol",
	})
	require.NoError(t, err)

	afterReset, err := GetCodexSettings(context.Background())
	require.NoError(t, err)
	for _, item := range afterReset.CatalogModels {
		if item.Slug == "gpt-5.6-sol" {
			require.False(t, item.BuiltinModified)
			require.Equal(t, int64(272000), item.ContextWindow)
		}
	}
}

func TestCodexModelCatalog_EnableSavedDirectory(t *testing.T) {
	for _, action := range []string{"enableCatalog", "syncBuiltin"} {
		t.Run(action, func(t *testing.T) {
			dir := setupCodexTestHome(t)
			config := "model = 'custom'\nmodel_reasoning_effort = 'high'\nservice_tier = 'fast'\n[features]\ndaemon_auto_start = false\n"
			models := `{"models":[{"slug":"custom","base_instructions":"test"}],"api_proxy_builtin_sync":{"entries":{}}}`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "models.json"), []byte(models), 0600))
			ctx := context.Background()
			before, err := GetCodexSettings(ctx)
			require.NoError(t, err)
			require.Empty(t, before.ModelCatalogJSON)
			_, err = SaveCodexModelCatalog(ctx, SaveCodexModelCatalogRequest{Action: action, Revision: before.CatalogRevision})
			require.NoError(t, err)
			doc := readCodexTOMLForTest(t, before.ConfigPath)
			require.Equal(t, before.ModelsPath, doc["model_catalog_json"])
			require.Equal(t, "custom", doc["model"])
			require.Equal(t, "high", doc["model_reasoning_effort"])
			require.Equal(t, "fast", doc["service_tier"])
			require.Equal(t, map[string]any{"daemon_auto_start": false}, doc["features"])
			raw, err := os.ReadFile(before.ModelsPath)
			require.NoError(t, err)
			require.Equal(t, models, string(raw))

			after, err := GetCodexSettings(ctx)
			require.NoError(t, err)
			require.False(t, after.ExternalCatalog)
			_, err = SaveCodexModelCatalog(ctx, SaveCodexModelCatalogRequest{Action: "delete", Revision: after.CatalogRevision, Slug: "custom"})
			require.NoError(t, err)
			require.NotContains(t, readCodexTOMLForTest(t, before.ConfigPath), "model_catalog_json")
		})
	}
}

func TestCodexModelCatalog_ProtectExternalAndEmptyCatalog(t *testing.T) {
	dir := setupCodexTestHome(t)
	ctx := context.Background()
	before, err := GetCodexSettings(ctx)
	require.NoError(t, err)
	_, err = SaveCodexModelCatalog(ctx, SaveCodexModelCatalogRequest{Action: "enableCatalog", Revision: before.CatalogRevision})
	require.ErrorContains(t, err, "目录为空")
	require.NoFileExists(t, before.ConfigPath)

	config := "model_catalog_json = 'other.json'\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0600))
	loaded, err := GetCodexSettings(ctx)
	require.NoError(t, err)
	require.True(t, loaded.ExternalCatalog)
	for _, action := range []string{"upsert", "resetBuiltin", "setDefault", "enableCatalog", "syncBuiltin", "delete"} {
		_, err := SaveCodexModelCatalog(ctx, SaveCodexModelCatalogRequest{
			Action: action, Revision: loaded.CatalogRevision, Slug: "custom", ContextWindow: 1000,
		})
		require.ErrorContains(t, err, "其他模型目录")
	}
	raw, err := os.ReadFile(loaded.ConfigPath)
	require.NoError(t, err)
	require.Equal(t, config, string(raw))
	require.NoFileExists(t, loaded.ModelsPath)
}

func TestCodexModelCatalog_AddCustomPreservesLegacyEdits(t *testing.T) {
	dir := setupCodexTestHome(t)
	entry := json.RawMessage(`{"slug":"builtin","display_name":"Official","model_messages":{"instructions_template":"test"}}`)
	fetchCodexBuiltinCatalog = func(context.Context) (*codexBuiltinCatalog, error) {
		return &codexBuiltinCatalog{entries: []json.RawMessage{entry}, index: map[string]json.RawMessage{"builtin": entry}}, nil
	}
	legacy := `{"models":[{"slug":"builtin","display_name":"Edited","base_instructions":"test"}]}`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "models.json"), []byte(legacy), 0600))
	ctx := context.Background()
	before, err := GetCodexSettings(ctx)
	require.NoError(t, err)
	require.Len(t, before.CatalogModels, 1)
	require.True(t, before.CatalogModels[0].BuiltinModified)
	_, err = SaveCodexModelCatalog(ctx, SaveCodexModelCatalogRequest{
		Action: "upsert", Revision: before.CatalogRevision, Slug: "custom", ContextWindow: 400000,
	})
	require.NoError(t, err)
	after, err := GetCodexSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, after.ModelsPath, after.ModelCatalogJSON)
	require.Empty(t, after.Model)
	require.Len(t, after.CatalogModels, 2)
	require.Equal(t, "Edited", after.CatalogModels[0].DisplayName)
	require.Equal(t, "custom", after.CatalogModels[1].Slug)
	_, err = SaveCodexModelCatalog(ctx, SaveCodexModelCatalogRequest{Action: "resetBuiltin", Revision: after.CatalogRevision, Slug: "builtin"})
	require.NoError(t, err)
	reset, err := GetCodexSettings(ctx)
	require.NoError(t, err)
	require.Zero(t, reset.BuiltinUpdateCount)
	require.Equal(t, "Official", reset.CatalogModels[0].DisplayName)
}

func TestEnvWithOverride(t *testing.T) {
	result := envWithOverride([]string{"PATH=/bin", "codex_home=/old", "HOME=/u"}, "CODEX_HOME", "/new")
	require.Equal(t, []string{"PATH=/bin", "HOME=/u", "CODEX_HOME=/new"}, result)
}
