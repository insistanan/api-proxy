package skills

import (
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients/officialskills"
	"os"
	"path/filepath"
	"testing"
)

func TestOfficialInstallKeepsModifiedFiles(t *testing.T) {
	for _, p := range officialskills.Catalog {
		t.Run(p.ID, func(t *testing.T) {
			opts := LocationOptions{ProjectDir: t.TempDir()}
			files, err := p.Files()
			require.NoError(t, err)
			require.Contains(t, files, "SKILL.md")
			require.NotContains(t, files, "config.json")
			before, err := InspectOfficial(opts, p.ID, p.Version)
			require.NoError(t, err)
			require.Empty(t, before.Installed)
			require.NoError(t, InstallOfficial(opts, nil, p.ID, p.Version, "", files))
			installed, err := InspectOfficial(opts, p.ID, "2.0.0")
			require.NoError(t, err)
			require.True(t, installed.Update)
			require.False(t, installed.Conflict)
			require.Error(t, InstallOfficial(opts, nil, p.ID, "0.0.1", installed.Revision, files))
			path := filepath.Join(opts.ProjectDir, p.ID, "SKILL.md")
			require.NoError(t, os.WriteFile(path, []byte("local"), 0600))
			require.Error(t, InstallOfficial(opts, nil, p.ID, "2.0.0", installed.Revision, files))
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, "local", string(raw))
		})
	}
}
