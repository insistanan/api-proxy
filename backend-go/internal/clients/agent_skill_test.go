package clients

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/clients/builtinskills"
	"insistanan/api-proxy/internal/clients/skills"
)

func TestAgentSkill_OpenCodeUsesEnabledCopyInDiscoveryOrder(t *testing.T) {
	const name = "agent-orchestration"
	var pkg builtinskills.Package
	for _, candidate := range builtinskills.Catalog {
		if candidate.ID == name {
			pkg = candidate
			break
		}
	}
	require.NotEmpty(t, pkg.Version)
	files, err := pkg.Files()
	require.NoError(t, err)
	for _, tc := range []struct {
		name    string
		enabled []string
		want    string
	}{
		{"通用与 Claude", []string{"agents", "claude-code"}, "agents"},
		{"专属优先", []string{"opencode", "agents"}, "opencode"},
		{"仅 Claude 不授权", []string{"claude-code"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, project := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("OPENCODE_CONFIG", filepath.Join(home, "opencode", "opencode.json"))
			t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
			api := NewSkillsAPI(func() (string, error) { return project, nil })
			opts, locations, err := api.managedLocations()
			require.NoError(t, err)
			var selected []skills.Location
			for _, key := range tc.enabled {
				selected = append(selected, locations[key])
			}
			require.NoError(t, skills.InstallBuiltin(opts, selected, name, pkg.Version, "", files, false))
			scripts, err := api.enabledAgentScripts("opencode")
			if tc.want == "" {
				require.ErrorContains(t, err, "启用")
				return
			}
			require.NoError(t, err)
			script := filepath.Join(locations[tc.want].Path, name, "scripts", "flow.py")
			want := []string{script}
			if tc.want == "opencode" {
				want = append(want, filepath.Join(locations["agents"].Path, name, "scripts", "flow.py"))
			}
			require.Equal(t, want, scripts)
			require.NoError(t, os.WriteFile(script, []byte("# modified"), 0600))
			_, err = api.enabledAgentScripts("opencode")
			require.ErrorContains(t, err, "重新同步")
			if tc.want == "agents" {
				require.NoError(t, os.MkdirAll(filepath.Join(locations["opencode"].Path, name), 0700))
				_, err = api.enabledAgentScripts("opencode")
				require.ErrorContains(t, err, "覆盖")
			}
		})
	}
}
