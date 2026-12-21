package clients

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/piagent"
)

func TestPiAgentFirstSave_MissingConfigDir(t *testing.T) {
	for _, tc := range []struct {
		missing string
		file    piagent.FileKind
	}{
		{".pi/agent", piagent.FileModels},
		{"agent", piagent.FileSettings},
	} {
		t.Run(tc.missing, func(t *testing.T) {
			root := t.TempDir()
			dir := filepath.Join(root, tc.missing)
			t.Setenv("PI_CODING_AGENT_DIR", dir)
			api, err := NewPiAgentAPI()
			require.NoError(t, err)
			status, err := piagent.InspectStatus()
			require.NoError(t, err)
			require.False(t, status.Exists)
			require.True(t, status.Writable)
			for _, file := range status.Files {
				require.False(t, file.Exists)
				require.True(t, file.Writable)
				require.Empty(t, file.Revision)
			}
			_, err = api.ListProviders()
			require.NoError(t, err)
			_, err = api.GetModelSettings()
			require.NoError(t, err)
			entries, err := os.ReadDir(root)
			require.NoError(t, err)
			require.Empty(t, entries, "读取配置不应创建目录或残留探针")

			if tc.file == piagent.FileModels {
				_, err = api.CreateProvider(t.Context(), CreatePiAgentProviderRequest{
					ID:       "example",
					Provider: piagent.ProviderConfig{API: "openai-responses"},
				})
			} else {
				_, err = api.UpdateModelSettings(t.Context(), UpdatePiAgentModelSettingsRequest{
					Settings: piagent.ModelSettingsView{DefaultThinkingLevel: "high"},
				})
			}
			require.NoError(t, err)
			status, err = piagent.InspectStatus()
			require.NoError(t, err)
			require.True(t, status.Exists)
			require.True(t, status.Writable)
			file := status.Files[string(tc.file)]
			require.True(t, file.Exists)
			require.NotEmpty(t, file.Revision)
		})
	}
}

func TestPiAgentStatus_PathOccupiedByFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".pi")
	require.NoError(t, os.WriteFile(path, []byte("existing"), 0600))
	for _, dir := range []string{path, filepath.Join(path, "agent")} {
		t.Setenv("PI_CODING_AGENT_DIR", dir)
		_, err := piagent.InspectStatus()
		require.Error(t, err)
	}
}
