package mcpsync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStateFollowsStorePath(t *testing.T) {
	root := t.TempDir()
	activePath := filepath.Join(root, "mcp.json")
	svc := NewService(NewDynamicStore(func() (string, error) { return activePath, nil }))
	_, err := svc.Save("", []Server{{Name: "demo", Transport: TransportStdio, Command: "example"}})
	require.NoError(t, err)
	newPath := filepath.Join(root, "other-mcp.json")
	require.NoError(t, os.Rename(activePath, newPath))
	activePath = newPath

	state, err := svc.State()
	require.NoError(t, err)
	require.Len(t, state.Servers, 1)
	require.Equal(t, "demo", state.Servers[0].Name)
}

func TestSaveAfterRestartRespectsOwnership(t *testing.T) {
	for _, edited := range []bool{false, true} {
		name := "清理尚未分发的删除"
		if edited {
			name = "保留本地修改"
		}
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "claude.json")
			store := NewStore(filepath.Join(root, "mcp.json"))
			adapter := NewClaudeCodeAdapter(func() (string, error) { return path, nil })
			server := Server{Name: "demo", Transport: TransportStdio, Command: "example", Agents: []AgentKey{AgentClaudeCode}}
			created, err := NewService(store, adapter).Save("", []Server{server})
			require.NoError(t, err)
			require.True(t, created.Agents[0].OK)

			raw, err := store.ReadRaw()
			require.NoError(t, err)
			file, err := decodeStoreFile(raw)
			require.NoError(t, err)
			file.Servers = nil
			raw, err = store.writeFile(&file)
			require.NoError(t, err)

			var local []byte
			if edited {
				local = []byte("{\"mcpServers\":{\"demo\":{\"command\":\"local-edit\"}}}")
				require.NoError(t, os.WriteFile(path, local, 0600))
			}
			result, err := NewService(store, adapter).Save(Revision(raw), nil)
			current, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			if edited {
				require.ErrorIs(t, err, ErrAgentConflict)
				require.Equal(t, local, current)
				return
			}
			require.NoError(t, err)
			require.True(t, result.Agents[0].OK)
			entries, err := adapter.Read(current)
			require.NoError(t, err)
			require.Empty(t, entries)
		})
	}
}
