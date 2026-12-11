package piagent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModelSettings_PreserveUnmanagedFieldsAndRevisions(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	store := NewStore("")
	view, _, raw, exists, err := store.ReadModelSettings()
	require.NoError(t, err)
	require.False(t, exists)
	require.Nil(t, raw)
	require.Nil(t, view.EnabledModels)

	path := filepath.Join(dir, string(FileSettings))
	original := []byte(`{"defaultProvider":"vendor","defaultModel":"model","enabledModels":[],"theme":{"name":"forest"}}`)
	require.NoError(t, os.WriteFile(path, original, 0600))
	view, _, raw, exists, err = store.ReadModelSettings()
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, "vendor", view.DefaultProvider)
	require.NotNil(t, view.EnabledModels)
	require.Empty(t, view.EnabledModels)

	_, err = store.UpdateModelSettings(view, "")
	require.ErrorIs(t, err, ErrRevisionRequired)
	_, err = store.UpdateModelSettings(view, "outdated")
	require.ErrorIs(t, err, ErrRevisionMismatch)
	view.DefaultProvider, view.DefaultModel, view.DefaultThinkingLevel = "other", "next", "high"
	view.EnabledModels = nil
	_, err = store.UpdateModelSettings(view, SHA256Hex(raw))
	require.NoError(t, err)
	updated, root, _, _, err := store.ReadModelSettings()
	require.NoError(t, err)
	require.Equal(t, view, updated)
	require.JSONEq(t, `{"name":"forest"}`, string(root["theme"]))
	require.NotContains(t, root, "enabledModels")
}

func TestModelSettings_RejectMalformedFieldsBeforeWriting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	store := NewStore("")
	path := filepath.Join(dir, string(FileSettings))
	for _, field := range []string{"defaultProvider", "defaultModel", "defaultThinkingLevel", "enabledModels"} {
		for _, value := range []string{"null", "42", "{}"} {
			t.Run(field+"/"+value, func(t *testing.T) {
				original, err := json.Marshal(map[string]json.RawMessage{field: json.RawMessage(value)})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(path, original, 0600))
				_, _, _, _, err = store.ReadModelSettings()
				require.ErrorContains(t, err, field)
				_, err = store.UpdateModelSettings(ModelSettingsView{}, SHA256Hex(original))
				require.ErrorContains(t, err, field)
				current, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, original, current)
			})
		}
	}
}
