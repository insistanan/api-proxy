package clients

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClaudeCodeSettings_PrivacyDefaultsOnSave(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	loaded, err := GetClaudeCodeSettings()
	require.NoError(t, err)
	require.NoFileExists(t, path)
	require.True(t, loaded.Runtime.PrivacyDefaultsPending)
	require.True(t, *loaded.Runtime.DisableTelemetry)
	require.True(t, *loaded.Runtime.DisableSuggestions)
	require.False(t, *loaded.Runtime.DisableTraffic)

	save := func(patch ClaudeCodeRuntime) {
		t.Helper()
		_, err := SaveClaudeCodeSettings(SaveClaudeCodeSettingsRequest{
			Revision: loaded.Revision, CredentialKind: "authToken", Runtime: &patch,
		})
		require.NoError(t, err)
		loaded, err = GetClaudeCodeSettings()
		require.NoError(t, err)
		require.False(t, loaded.Runtime.PrivacyDefaultsPending)
	}
	save(ClaudeCodeRuntime{})
	root := readClaudeCodeJSONForTest(t, path)
	require.Equal(t, false, root["promptSuggestionEnabled"])
	require.Equal(t, map[string]any{
		"DISABLE_TELEMETRY": "1", "DISABLE_ERROR_REPORTING": "1", "DISABLE_FEEDBACK_COMMAND": "1",
		"CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY": "1", "CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL": "1",
		"CLAUDE_CODE_DISABLE_TERMINAL_TITLE": "1", "CLAUDE_CODE_ATTRIBUTION_HEADER": "0",
		"CLAUDE_AUTOCOMPACT_PCT_OVERRIDE": "85",
	}, root["env"])
	save(ClaudeCodeRuntime{
		DisableTelemetry: claudeValue(false), DisableErrors: claudeValue(false), DisableSuggestions: claudeValue(false),
		DisableTitle: claudeValue(false), DisableAttribution: claudeValue(false),
	})
	save(ClaudeCodeRuntime{MaxContextTokens: claudeValue("256000")})
	require.Equal(t, "256000", *loaded.Runtime.MaxContextTokens)
	require.Equal(t, "85", *loaded.Runtime.AutoCompactPercent)
	require.Empty(t, *loaded.Runtime.AutoCompactWindow)
	require.False(t, loaded.Runtime.CompactDefaultPending)
	save(ClaudeCodeRuntime{AutoCompactPercent: claudeValue("75")})
	require.Equal(t, "75", *loaded.Runtime.AutoCompactPercent)
	save(ClaudeCodeRuntime{AutoCompactPercent: claudeValue("")})
	require.Empty(t, *loaded.Runtime.AutoCompactPercent)
	require.False(t, loaded.Runtime.CompactDefaultPending)
	require.False(t, *loaded.Runtime.DisableTelemetry)
	require.False(t, *loaded.Runtime.DisableErrors)
	require.False(t, *loaded.Runtime.DisableSuggestions)
	require.False(t, *loaded.Runtime.DisableTitle)
	require.False(t, *loaded.Runtime.DisableAttribution)
	require.True(t, *loaded.Runtime.DisableFeedback)
}

func TestClaudeCodeSettings_RuntimePatch(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
		"model":"opus", "autoCompactWindow":300000,
		"env":{"ANTHROPIC_DEFAULT_OPUS_MODEL":"gateway[1M]", "DISABLE_TELEMETRY":"0", "OTHER":"keep"}
	}`), 0600))
	loaded, err := GetClaudeCodeSettings()
	require.NoError(t, err)
	require.Equal(t, "opus", *loaded.Runtime.Model)
	require.True(t, *loaded.Runtime.DisableTelemetry)
	require.False(t, *loaded.Runtime.DisableTraffic)
	for i, item := range loaded.ModelDefaults {
		if item.Family == "opus" {
			require.True(t, item.Supports1M)
			require.Equal(t, "gateway", item.Model)
			loaded.ModelDefaults[i].Supports1M = false
		}
	}
	request := SaveClaudeCodeSettingsRequest{
		Revision: loaded.Revision, CredentialKind: "authToken", ModelDefaults: loaded.ModelDefaults,
		Runtime: &ClaudeCodeRuntime{
			MaxContextTokens: claudeValue("200000"), AutoCompactWindow: claudeValue("160k"), Disable1M: claudeValue(true),
			DisableTraffic: claudeValue(true), DisableMarketplace: claudeValue(true), DisableTitle: claudeValue(true),
			DisableSuggestions: claudeValue(true), DisableAttribution: claudeValue(true),
			EffortLevel: claudeValue("medium"), SubagentModel: claudeValue("haiku"),
		},
	}
	_, err = SaveClaudeCodeSettings(request)
	require.NoError(t, err)
	root := readClaudeCodeJSONForTest(t, path)
	require.Equal(t, false, root["promptSuggestionEnabled"])
	require.Equal(t, "medium", root["effortLevel"])
	require.Equal(t, float64(300000), root["autoCompactWindow"])
	require.Equal(t, map[string]any{
		"ANTHROPIC_DEFAULT_OPUS_MODEL": "gateway", "DISABLE_TELEMETRY": "0", "OTHER": "keep",
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS": "200000", "CLAUDE_CODE_AUTO_COMPACT_WINDOW": "160k",
		"CLAUDE_CODE_DISABLE_1M_CONTEXT": "1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		"CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL": "1", "CLAUDE_CODE_DISABLE_TERMINAL_TITLE": "1",
		"CLAUDE_CODE_ATTRIBUTION_HEADER": "0", "CLAUDE_CODE_SUBAGENT_MODEL": "haiku",
		"DISABLE_ERROR_REPORTING": "1", "DISABLE_FEEDBACK_COMMAND": "1", "CLAUDE_CODE_DISABLE_FEEDBACK_SURVEY": "1",
	}, root["env"])
	loaded, err = GetClaudeCodeSettings()
	require.NoError(t, err)
	require.True(t, *loaded.Runtime.DisableSuggestions)
	require.True(t, *loaded.Runtime.DisableTraffic)
	require.Equal(t, "160k", *loaded.Runtime.AutoCompactWindow)
	request.Revision = loaded.Revision
	request.Runtime = &ClaudeCodeRuntime{
		DisableTraffic: claudeValue(false), DisableSuggestions: claudeValue(false), AutoCompactWindow: claudeValue(""),
	}
	_, err = SaveClaudeCodeSettings(request)
	require.NoError(t, err)
	root = readClaudeCodeJSONForTest(t, path)
	require.Equal(t, true, root["promptSuggestionEnabled"])
	env := objectValue(root["env"])
	require.NotContains(t, env, claudeTraffic)
	require.NotContains(t, env, claudeAutoWindow)
	require.Equal(t, "0", env["DISABLE_TELEMETRY"])
	require.Equal(t, "200000", env[claudeMaxContext])
}

func TestClaudeCodeSettings_RejectInvalidRuntimeBeforeCommit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"env":{"ANTHROPIC_DEFAULT_SONNET_MODEL":"gateway[1m]"}}`)
	require.NoError(t, os.WriteFile(path, original, 0600))
	loaded, err := GetClaudeCodeSettings()
	require.NoError(t, err)
	for name, runtime := range map[string]ClaudeCodeRuntime{
		"existing suffix": {Disable1M: claudeValue(true)},
		"zero":            {MaxContextTokens: claudeValue("0")},
		"fraction":        {MaxContextTokens: claudeValue("1.5")},
		"too small":       {AutoCompactWindow: claudeValue("99k")},
		"contradictory":   {MaxContextTokens: claudeValue("400000"), Disable1M: claudeValue(true)},
		"over window":     {MaxContextTokens: claudeValue("1000000"), AutoCompactWindow: claudeValue("2M")},
		"unknown effort":  {EffortLevel: claudeValue("invalid")},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := SaveClaudeCodeSettings(SaveClaudeCodeSettingsRequest{
				Revision: loaded.Revision, CredentialKind: "authToken", Runtime: &runtime, SkipLogin: true,
			})
			require.Error(t, err)
			current, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, original, current)
			require.NoFileExists(t, filepath.Join(dir, ".claude.json"))
		})
	}
}
