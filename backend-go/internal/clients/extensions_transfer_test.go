package clients

import (
	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients/mcpsync"
	"insistanan/api-proxy/internal/clients/skills"
	"os"
	"path/filepath"
	"testing"
)

func TestExtensionsTransfer(t *testing.T) {
	root := t.TempDir()
	s := NewSkillsAPI(func() (string, error) { return root, nil })
	m := mcpsync.NewService(mcpsync.NewStore(filepath.Join(root, "mcp.json")))
	srv := mcpsync.Server{Name: "example", Transport: "stdio", Command: "example", Env: map[string]string{"KEY": "fixture-only"}}
	require.NoError(t, m.Restore("", []mcpsync.Server{srv}))
	require.NoError(t, os.MkdirAll(filepath.Join(root, "example", "scripts"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "example", "SKILL.md"), []byte("---\nname: example\ndescription: Test description\n---\n# Example\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "example", "scripts", "entry.js"), []byte("source"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "example", "config.json"), []byte("private"), 0600))
	sel := Selection{Skills: []string{"example"}, MCP: []string{"example"}}
	plain, err := s.ExportExtensions(m, Selection{MCP: sel.MCP})
	require.NoError(t, err)
	require.Contains(t, string(plain), "fixture-only")
	archive, err := s.ExportExtensions(m, Selection{Skills: sel.Skills})
	require.NoError(t, err)
	files, name, err := skills.ParseImported("example.zip", archive)
	require.NoError(t, err)
	require.Equal(t, "example", name)
	require.NotContains(t, files, "config.json")
	require.Equal(t, "source", string(files["scripts/entry.js"]))
	combo, err := s.ExportExtensions(m, sel)
	require.NoError(t, err)
	root = t.TempDir()
	m = mcpsync.NewService(mcpsync.NewStore(filepath.Join(root, "mcp.json")))
	plan, err := s.ImportExtensions(m, combo, "", nil)
	require.NoError(t, err)
	require.Len(t, plan.Entries, 2)
	require.NoFileExists(t, filepath.Join(root, "mcp.json"))
	result, err := s.ImportExtensions(m, combo, plan.Revision, []string{"mcp:example", "skill:example"})
	require.NoError(t, err)
	for _, e := range result.Entries {
		require.Equal(t, "已导入", e.Status)
	}
	servers, _, err := m.Snapshot()
	require.NoError(t, err)
	require.Equal(t, "fixture-only", servers[0].Env["KEY"])
	plan, err = s.ImportExtensions(m, combo, "", nil)
	require.NoError(t, err)
	require.True(t, plan.Entries[0].Conflict)
	require.NoError(t, os.WriteFile(filepath.Join(root, "example", "SKILL.md"), []byte("edited"), 0600))
	_, err = s.ImportExtensions(m, combo, plan.Revision, []string{"skill:example"})
	require.ErrorContains(t, err, "重新预览")
}
