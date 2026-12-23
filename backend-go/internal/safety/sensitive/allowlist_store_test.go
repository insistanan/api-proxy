package sensitive

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"insistanan/api-proxy/internal/infra/config"
)

func TestAllowlistRecovery_FollowsCommittedConfigAfterRestart(t *testing.T) {
	before := config.AllowlistEntrySnapshot{Entries: []string{"first", "second"}, Patterns: []string{"old-*"}}
	after := config.AllowlistEntrySnapshot{Entries: []string{"replacement"}, Patterns: []string{"new-*"}}
	for _, tc := range []struct {
		commitID string
		want     config.AllowlistEntrySnapshot
	}{{"original", before}, {"updated", after}} {
		t.Run(tc.commitID, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "rules.db")
			open := func() *AllowlistStore {
				t.Helper()
				store, err := NewAllowlistStore(path)
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, store.Close()) })
				return store
			}
			store := open()
			require.NoError(t, store.ReplaceAllowlist(before.Entries, before.Patterns))
			require.NoError(t, store.PrepareAllowlist("updated", before, after))
			require.Error(t, store.PrepareAllowlist("overlap", after, before))
			require.NoError(t, store.Close())
			store = open()
			require.NoError(t, store.ResolveAllowlist(tc.commitID))
			require.NoError(t, store.ResolveAllowlist("later"))
			got, err := store.LoadAllowlist()
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
