package skills

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBaseLocations_DSH(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, configured := range []string{"", filepath.Join(home, "custom")} {
		t.Setenv("DSH_HOME", configured)
		locations, err := BaseLocations(LocationOptions{ProjectDir: filepath.Join(home, "project")})
		require.NoError(t, err)
		byKey := make(map[string]Location)
		for _, location := range locations {
			byKey[location.Key] = location
		}
		root := configured
		if root == "" {
			root = filepath.Join(home, ".dsh")
		}
		require.Equal(t, filepath.Join(root, "skills"), byKey["dsh"].Path)
		require.False(t, byKey["dsh"].ReadOnly)
		require.True(t, IsManagedAgentKey("dsh"))
		require.Equal(t, filepath.Join(home, ".agents", "skills"), byKey["agents"].Path)
	}
}
