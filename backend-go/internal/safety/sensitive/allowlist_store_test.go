package sensitive

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
)

func TestAllowlistStore_ReplaceAndLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.db")
	open := func() *AllowlistStore {
		t.Helper()
		store, err := NewAllowlistStore(path)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, store.Close()) })
		return store
	}
	before := config.AllowlistEntrySnapshot{Entries: []string{"first", "second"}, Patterns: []string{"old-*"}}
	after := config.AllowlistEntrySnapshot{Entries: []string{"replacement"}, Patterns: []string{"new-*"}}
	store := open()
	require.NoError(t, store.ReplaceAllowlist(before.Entries, before.Patterns))
	require.NoError(t, store.ReplaceAllowlist(after.Entries, after.Patterns))
	require.Error(t, store.ReplaceAllowlist([]string{""}, nil))
	require.NoError(t, store.Close())
	store = open()
	got, err := store.LoadAllowlist()
	require.NoError(t, err)
	require.Equal(t, after, got)
}
