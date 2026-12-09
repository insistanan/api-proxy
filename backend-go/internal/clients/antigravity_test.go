package clients

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"insistanan/api-proxy/internal/clients/filetxn"
)

func TestAntigravitySettings_CreateBackupAndRejectStaleRevision(t *testing.T) {
	root := t.TempDir()
	t.Setenv("USERPROFILE", root)
	t.Setenv("HOME", root)
	initial, err := GetAntigravitySettings()
	require.NoError(t, err)
	require.False(t, initial.Exists)
	require.True(t, initial.Writable)
	require.Equal(t, "missing", initial.Revision)
	_, err = os.Stat(filepath.Dir(initial.Path))
	require.True(t, os.IsNotExist(err), "读取不创建客户端目录")
	_, err = SaveAntigravitySettings(SaveAntigravitySettingsRequest{Revision: initial.Revision, Settings: json.RawMessage(`{"modelProvider":"gemini","custom":{"keep":true}}`)})
	require.NoError(t, err)
	loaded, err := GetAntigravitySettings()
	require.NoError(t, err)
	require.True(t, loaded.Exists)
	_, err = SaveAntigravitySettings(SaveAntigravitySettingsRequest{Revision: initial.Revision, Settings: json.RawMessage(`{}`)})
	require.ErrorIs(t, err, filetxn.ErrConflict)
	_, err = SaveAntigravitySettings(SaveAntigravitySettingsRequest{Revision: loaded.Revision, Settings: json.RawMessage(`{"modelProvider":"gemini","custom":{"keep":true},"verbosity":"low"}`)})
	require.NoError(t, err)
	backups, err := os.ReadDir(filepath.Join(filepath.Dir(loaded.Path), "backups"))
	require.NoError(t, err)
	require.Len(t, backups, 1)
	backup, err := os.ReadFile(filepath.Join(filepath.Dir(loaded.Path), "backups", backups[0].Name()))
	require.NoError(t, err)
	require.JSONEq(t, string(loaded.Settings), string(backup))
}

func TestAntigravitySettings_RejectInvalidObjects(t *testing.T) {
	for _, raw := range []string{`null`, `[]`, `"text"`, `{`, ``} {
		t.Run(raw, func(t *testing.T) {
			_, err := SaveAntigravitySettings(SaveAntigravitySettingsRequest{Settings: json.RawMessage(raw)})
			require.Error(t, err)
		})
	}
}
