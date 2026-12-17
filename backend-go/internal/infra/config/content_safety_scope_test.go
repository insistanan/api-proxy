package config

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIPMaskScope_MigrationAndReload(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	initial, err := cm.ExportConfig()
	require.NoError(t, err)
	require.Equal(t, SensitiveInfoIPMaskScopePublic, cm.GetSettings().ContentSafety.SensitiveInfo.IPMaskScope)
	for _, tc := range []struct{ field, want string }{
		{"missing", "public"}, {"", "public"}, {"all", "all"}, {"public", "public"},
	} {
		var raw map[string]any
		require.NoError(t, json.Unmarshal(initial, &raw))
		delete(raw, "schemaVersion")
		info := raw["settings"].(map[string]any)["contentSafety"].(map[string]any)["sensitiveInfo"].(map[string]any)
		if tc.field == "missing" {
			delete(info, "ipMaskScope")
		} else {
			info["ipMaskScope"] = tc.field
		}
		legacy, err := json.Marshal(raw)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(cm.configFile, legacy, 0o600))
		require.NoError(t, cm.reloadFromDisk())
		require.Equal(t, tc.want, cm.GetSettings().ContentSafety.SensitiveInfo.IPMaskScope)
	}
}

func TestIPMaskScope_VersionedFileWithOmittedScope(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	data, err := cm.ExportConfig()
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	require.Equal(t, float64(currentConfigSchema), raw["schemaVersion"])
	safety := raw["settings"].(map[string]any)["contentSafety"].(map[string]any)
	safety["enabled"] = true
	delete(safety["sensitiveInfo"].(map[string]any), "ipMaskScope")
	data, err = json.Marshal(raw)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(cm.configFile, data, 0o600))
	require.NoError(t, cm.reloadFromDisk())
	require.True(t, cm.GetContentSafetyConfig().Enabled)
	require.Equal(t, SensitiveInfoIPMaskScopePublic, cm.GetContentSafetyConfig().SensitiveInfo.IPMaskScope)
}

func TestIPMaskScope_DisabledDraftSurvivesExportAndInvalidReload(t *testing.T) {
	cm := newTransactionTestManager(t, "messages")
	for _, scope := range []string{"all", "", "future"} {
		settings := cm.GetSettings()
		settings.ContentSafety.Enabled = false
		settings.ContentSafety.SensitiveInfo.IPMaskScope = scope
		require.NoError(t, cm.UpdateSettings(settings))
		exported, err := cm.ExportConfig()
		require.NoError(t, err)
		candidate, _, err := cm.prepareCandidate(exported)
		require.NoError(t, err)
		require.Equal(t, scope, candidate.Settings.ContentSafety.SensitiveInfo.IPMaskScope)
	}
	before, revision := cm.GetContentSafetySnapshot()
	exported, err := cm.ExportConfig()
	require.NoError(t, err)
	var raw map[string]any
	require.NoError(t, json.Unmarshal(exported, &raw))
	safety := raw["settings"].(map[string]any)["contentSafety"].(map[string]any)
	safety["enabled"] = true
	write := func() {
		data, err := json.Marshal(raw)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(cm.configFile, data, 0o600))
	}
	write()
	require.Error(t, cm.reloadFromDisk())
	current, rev := cm.GetContentSafetySnapshot()
	require.Equal(t, revision, rev)
	require.Equal(t, before, current)
	safety["sensitiveInfo"].(map[string]any)["ipMaskScope"] = "all"
	write()
	require.NoError(t, cm.reloadFromDisk())
	current, rev = cm.GetContentSafetySnapshot()
	require.NotEqual(t, revision, rev)
	require.Equal(t, "all", current.SensitiveInfo.IPMaskScope)
	require.Equal(t, "future", before.SensitiveInfo.IPMaskScope)
}
