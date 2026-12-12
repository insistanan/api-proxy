package piagent

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMutateProviders_PreserveUnmanagedFields(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", dir)
	path := filepath.Join(dir, string(FileModels))
	original := []byte(`{"custom":{"enabled":true},"providers":{"route":{"name":"Old","apiKey":"keep-secret","extension":{"mode":"custom"}}}}`)
	require.NoError(t, os.WriteFile(path, original, 0600))
	store := NewStore(t.TempDir())
	result, err := store.MutateProviders(SHA256Hex(original), func(providers map[string]ProviderConfig, raw []byte) error {
		require.Equal(t, original, raw)
		provider := providers["route"]
		provider.Name = "New"
		providers["route"] = provider
		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, result.Backup)
	providers, root, raw, exists, err := store.ReadProviders()
	require.NoError(t, err)
	require.True(t, exists)
	require.Equal(t, SHA256Hex(raw), result.Revision)
	require.Equal(t, "New", providers["route"].Name)
	require.Equal(t, "keep-secret", providers["route"].APIKey)
	require.JSONEq(t, `{"mode":"custom"}`, string(providers["route"].Extra["extension"]))
	require.JSONEq(t, `{"enabled":true}`, string(root["custom"]))
}

func TestMutateProviders_RejectFailedOrConflictingEdits(t *testing.T) {
	mutationErr := errors.New("edit rejected")
	for _, test := range []struct {
		name     string
		revision string
		external bool
		editErr  error
		wantErr  error
	}{
		{name: "revision required", wantErr: ErrRevisionRequired},
		{name: "stale revision", revision: "stale", wantErr: ErrRevisionMismatch},
		{name: "external edit during mutation", revision: "current", external: true, wantErr: ErrRevisionMismatch},
		{name: "mutation error", revision: "current", editErr: mutationErr, wantErr: mutationErr},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("PI_CODING_AGENT_DIR", dir)
			path := filepath.Join(dir, string(FileModels))
			original := []byte(`{"providers":{"route":{"name":"Original"}}}`)
			require.NoError(t, os.WriteFile(path, original, 0600))
			revision := test.revision
			if revision == "current" {
				revision = SHA256Hex(original)
			}
			expected := original
			_, err := NewStore("").MutateProviders(revision, func(providers map[string]ProviderConfig, _ []byte) error {
				delete(providers, "route")
				if test.external {
					expected = []byte(`{"custom":"external"}`)
					require.NoError(t, os.WriteFile(path, expected, 0600))
				}
				return test.editErr
			})
			require.ErrorIs(t, err, test.wantErr)
			current, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, expected, current)
		})
	}
}
