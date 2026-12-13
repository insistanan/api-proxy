package clients_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func TestClientSettingsServices_ConflictPreservesFiles(t *testing.T) {
	for _, test := range []struct {
		name    string
		prepare func(*testing.T, string) (string, []byte, string, func(string) error)
	}{
		{"Claude Code", func(t *testing.T, dir string) (string, []byte, string, func(string) error) {
			t.Setenv("CLAUDE_CONFIG_DIR", dir)
			path := filepath.Join(dir, "settings.json")
			raw := []byte(`{"custom":"keep","env":{"ANTHROPIC_AUTH_TOKEN":"original-secret"}}`)
			require.NoError(t, os.WriteFile(path, raw, 0600))
			view, err := clients.GetClaudeCodeSettings()
			require.NoError(t, err)
			require.NotEqual(t, "original-secret", view.CredentialMasked)
			return path, raw, view.Revision, func(revision string) error {
				_, err := clients.SaveClaudeCodeSettings(clients.SaveClaudeCodeSettingsRequest{
					Revision: revision, BaseURL: "https://new.example/v1", CredentialKind: "authToken", CredentialAction: "keep",
				})
				return err
			}
		}},
		{"OpenCode", func(t *testing.T, dir string) (string, []byte, string, func(string) error) {
			path := filepath.Join(dir, "opencode.json")
			t.Setenv("OPENCODE_CONFIG", path)
			raw := []byte(`{"custom":"keep","model":"route/model","provider":{"route":{"npm":"@ai-sdk/openai-compatible","options":{"apiKey":"original-secret"}}}}`)
			require.NoError(t, os.WriteFile(path, raw, 0600))
			view, err := clients.GetOpenCodeConfig()
			require.NoError(t, err)
			return path, raw, view.Revision, func(revision string) error {
				_, _, err := clients.SaveOpenCodeConfig(clients.SaveOpenCodeConfigRequest{
					Revision: &revision, Providers: []clients.SaveOpenCodeProvider{{ID: "route", Protocol: "chat", BaseURL: "https://new.example/v1", APIKeyAction: "keep"}},
				})
				return err
			}
		}},
		{"Codex", func(t *testing.T, dir string) (string, []byte, string, func(string) error) {
			t.Setenv("CODEX_HOME", dir)
			path := filepath.Join(dir, "config.toml")
			raw := []byte("custom = \"keep\"\nmodel_provider = \"route\"\n[model_providers.route]\nname = \"Route\"\nbase_url = \"https://old.example/v1\"\n")
			auth := []byte(`{"OPENAI_API_KEY":"original-secret"}`)
			require.NoError(t, os.WriteFile(path, raw, 0600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "auth.json"), auth, 0600))
			return path, raw, filetxn.RevisionSet(raw, auth), func(revision string) error {
				_, _, err := clients.SaveCodexSettings(clients.SaveCodexSettingsRequest{
					Revision: revision, Provider: "route", BaseURL: "https://new.example/v1", APIKeyAction: "keep",
				})
				return err
			}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			path, original, revision, save := test.prepare(t, t.TempDir())
			require.ErrorIs(t, save("stale"), filetxn.ErrConflict)
			current, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, original, current)
			require.NoError(t, save(revision))
			updated, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Contains(t, string(updated), "keep")
			require.Contains(t, string(updated), "https://new.example/v1")
			require.ErrorIs(t, save(revision), filetxn.ErrConflict)
			current, err = os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, updated, current)
		})
	}
}

func TestSkillTranslationService_UsesInjectedRedactor(t *testing.T) {
	root := t.TempDir()
	skillDir := filepath.Join(root, "sample")
	require.NoError(t, os.MkdirAll(skillDir, 0700))
	original := []byte("---\nname: sample\ndescription: Example skill\n---\n# Example\nKeep this original.\n")
	skillPath := filepath.Join(skillDir, "SKILL.md")
	require.NoError(t, os.WriteFile(skillPath, original, 0600))
	synctest.Test(t, func(t *testing.T) {
		service := clients.NewSkillsAPI(func() (string, error) { return root, nil })
		defer func() { require.NoError(t, service.CloseSkillTranslations()) }()
		task, err := service.StartSkillTranslation(clients.SkillTranslationRequest{
			ChannelID: "channel", Protocol: "messages", Model: "model", Names: []string{"sample"},
		}, func(context.Context, string, string, string, string, string) (string, string, error) {
			return "", "", errors.New("test-secret")
		}, func(message string) string { return strings.ReplaceAll(message, "test-secret", "[redacted]") })
		require.NoError(t, err)
		synctest.Wait()
		result := service.SkillTranslationStatus()
		require.NotNil(t, result)
		require.Equal(t, task.ID, result.ID)
		require.False(t, result.Running)
		require.Equal(t, "failed", result.Status)
		require.Len(t, result.Failures, 1)
		require.Equal(t, "[redacted]", result.Failures[0].Error)
		result.Failures[0].Error = "changed snapshot"
		require.Equal(t, "[redacted]", service.SkillTranslationStatus().Failures[0].Error)
		_, err = service.CancelSkillTranslation("stale-task")
		require.ErrorIs(t, err, clients.ErrSkillTranslationChanged)
	})
	current, err := os.ReadFile(skillPath)
	require.NoError(t, err)
	require.Equal(t, original, current)
}

func TestClaudeCodeSettings_FastModeRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"custom":"keep","env":{"ANTHROPIC_AUTH_TOKEN":"secret-token"}}`), 0600))

	view, err := clients.GetClaudeCodeSettings()
	require.NoError(t, err)
	require.False(t, view.FastMode)
	require.False(t, view.SkipFastModeOrgCheck)

	_, err = clients.SaveClaudeCodeSettings(clients.SaveClaudeCodeSettingsRequest{
		Revision:             view.Revision,
		BaseURL:              "https://proxy.example",
		CredentialKind:       "authToken",
		CredentialAction:     "keep",
		FastMode:             true,
		SkipFastModeOrgCheck: true,
	})
	require.NoError(t, err)

	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"fastMode": true`)
	require.Contains(t, string(raw), `"CLAUDE_CODE_SKIP_FAST_MODE_ORG_CHECK": "1"`)
	require.Contains(t, string(raw), `"custom": "keep"`)

	view, err = clients.GetClaudeCodeSettings()
	require.NoError(t, err)
	require.True(t, view.FastMode)
	require.True(t, view.SkipFastModeOrgCheck)

	_, err = clients.SaveClaudeCodeSettings(clients.SaveClaudeCodeSettingsRequest{
		Revision:             view.Revision,
		BaseURL:              "https://proxy.example",
		CredentialKind:       "authToken",
		CredentialAction:     "keep",
		FastMode:             false,
		SkipFastModeOrgCheck: false,
	})
	require.NoError(t, err)

	raw, err = os.ReadFile(path)
	require.NoError(t, err)
	require.NotContains(t, string(raw), `"fastMode"`)
	require.NotContains(t, string(raw), `CLAUDE_CODE_SKIP_FAST_MODE_ORG_CHECK`)
}
