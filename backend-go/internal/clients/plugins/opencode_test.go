package plugins

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func TestOpenCodePlugins_PreserveOptionsCommentsAndRevision(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPENCODE_CONFIG", "")
	t.Setenv("OPENCODE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "opencode.jsonc")
	raw := []byte(`{
 // keep
 "plugin":[["legacy",{"key":"private"}]],
 "plugins":[{"package":"@team/example@1.2.3","options":{"key":"private"}}, "another",],
 "providers":{"demo":{}},
}`)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	svc := New(nil)
	ctx := context.Background()
	list := func() Listing {
		l, err := svc.List(ctx, "opencode", "", false, "", 0)
		require.NoError(t, err)
		payload, err := json.Marshal(l)
		require.NoError(t, err)
		require.NotContains(t, string(payload), "private")
		return l
	}
	l := list()
	require.Len(t, l.Installed, 3)
	action := Action{Agent: "opencode", Operation: "toggle", ID: l.Installed[1].ID, Revision: l.Revision}
	_, err := svc.Execute(ctx, action)
	require.NoError(t, err)
	_, err = svc.Execute(ctx, action)
	require.ErrorIs(t, err, filetxn.ErrConflict)
	disabled := list()
	require.Len(t, disabled.Installed, 3)
	require.False(t, disabled.Installed[2].Enabled)
	action.ID = disabled.Installed[2].ID
	action.Revision = disabled.Revision
	action.Enabled = true
	_, err = svc.Execute(ctx, action)
	require.NoError(t, err)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(after), "// keep")
	require.Contains(t, string(after), `"options":{"key":"private"}`)
	require.Contains(t, string(after), `"providers":{"demo":{}}`)
	require.Equal(t, "@team/example", list().Installed[1].Name)
}

func TestOpenCodePlugins_RejectDuplicateAndUnsafePackages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "opencode.json")
	t.Setenv("OPENCODE_CONFIG", path)
	svc := New(nil)
	ctx := context.Background()
	for _, id := range []string{"file:///tmp/example", "../package", "@scope/bad@invalid path", "example@1.2.3", "second@latest"} {
		l, err := svc.List(ctx, "opencode", "", false, "", 0)
		require.NoError(t, err)
		_, err = svc.Execute(ctx, Action{Agent: "opencode", ID: id, Operation: "add", Revision: l.Revision})
		if id == "example@1.2.3" || id == "second@latest" {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
	l, err := svc.List(ctx, "opencode", "", false, "", 0)
	require.NoError(t, err)
	require.Len(t, l.Installed, 2)
	_, err = svc.Execute(ctx, Action{Agent: "opencode", ID: "example", Operation: "add", Revision: l.Revision})
	require.Error(t, err)
	_, err = svc.Execute(ctx, Action{Agent: "opencode", ID: l.Installed[0].ID, Operation: "remove", Revision: l.Revision})
	require.NoError(t, err)
	l, err = svc.List(ctx, "opencode", "", false, "", 0)
	require.NoError(t, err)
	require.Len(t, l.Installed, 1)
	require.Equal(t, "second", l.Installed[0].Name)
}
