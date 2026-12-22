package filetxn

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCommit_ReportsOnlyReplacedFilesOnLateConflict(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "first.json")
	last := filepath.Join(dir, "last.json")
	// 两份计划基于同一个缺失快照，第一份发布后，第二份在 Replace 复查时必然冲突。
	err := Commit(
		Change{Path: filepath.Join(dir, "unchanged.json")},
		Change{Path: first, Next: []byte(`{"version":1}`)},
		Change{Path: first, Next: []byte(`{"version":2}`)},
		Change{Path: last, Next: []byte(`{}`)},
	)
	var partial *CommitError
	require.ErrorAs(t, err, &partial)
	require.ErrorIs(t, err, ErrConflict)
	require.True(t, Committed(err))
	require.Equal(t, []string{first}, partial.Files)
	current, err := os.ReadFile(first)
	require.NoError(t, err)
	require.JSONEq(t, `{"version":1}`, string(current))
	require.NoFileExists(t, last)
}
