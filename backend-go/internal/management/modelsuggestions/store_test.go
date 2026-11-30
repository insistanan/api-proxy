package modelsuggestions

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModelSuggestions_PreserveAssignmentsAndDeletionsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "model-suggestions.db")
	open := func() *Store {
		store, err := Open(ctx, path)
		require.NoError(t, err)
		return store
	}
	store := open()
	defaults, err := store.List(ctx)
	require.NoError(t, err)
	require.Contains(t, defaults, Entry{Name: "gpt-5", Protocols: []string{"responses", "chat"}})
	require.Contains(t, defaults, Entry{Name: "gpt-image-2", Protocols: []string{"images"}})

	entries := []Entry{
		{Name: " custom-model ", Protocols: []string{"messages", "chat"}},
		{Name: "unassigned"},
	}
	want := []Entry{
		{Name: "custom-model", Protocols: []string{"messages", "chat"}},
		{Name: "unassigned", Protocols: []string{}},
	}
	saved, err := store.Save(ctx, entries)
	require.NoError(t, err)
	require.Equal(t, want, saved)
	_, err = store.Save(ctx, []Entry{{Name: "bad", Protocols: []string{"unknown"}}})
	require.ErrorIs(t, err, ErrInvalid)
	require.NoError(t, store.Close())

	store = open()
	saved, err = store.List(ctx)
	require.NoError(t, err)
	require.Equal(t, want, saved)
	_, err = store.Save(ctx, []Entry{})
	require.NoError(t, err)
	require.NoError(t, store.Close())

	store = open()
	t.Cleanup(func() { require.NoError(t, store.Close()) })
	saved, err = store.List(ctx)
	require.NoError(t, err)
	require.Equal(t, []Entry{}, saved)
}
