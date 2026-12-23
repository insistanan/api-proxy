package sqlitedb

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestReadPool_VisibilityAndReadOnly(t *testing.T) {
	for _, path := range []string{":memory:", filepath.Join(t.TempDir(), "读池 #1.db")} {
		writer, err := Open(path)
		require.NoError(t, err)
		_, err = writer.Exec(`CREATE TABLE samples(id INTEGER PRIMARY KEY)`)
		require.NoError(t, err)
		reader, err := OpenReadPool(path, writer)
		require.NoError(t, err)
		require.Equal(t, 1, writer.Stats().MaxOpenConnections)
		if path == ":memory:" {
			require.Same(t, writer, reader)
		} else {
			require.NotSame(t, writer, reader)
			require.Equal(t, 4, reader.Stats().MaxOpenConnections)
			_, err = reader.Exec(`INSERT INTO samples VALUES (2)`)
			require.Error(t, err)
		}
		_, err = writer.Exec(`INSERT INTO samples VALUES (1)`)
		require.NoError(t, err)
		var count int
		require.NoError(t, reader.QueryRow(`SELECT count(*) FROM samples`).Scan(&count))
		require.Equal(t, 1, count)
		require.NoError(t, ClosePools(writer, reader))
		require.Error(t, reader.Ping())
		require.Error(t, writer.Ping())
	}
}

func TestReadPool_WriterDoesNotChangeOpenSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "snapshot.db")
	writer, err := Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, writer.Close()) })
	_, err = writer.Exec(`CREATE TABLE samples(id INTEGER PRIMARY KEY)`)
	require.NoError(t, err)
	reader, err := OpenReadPool(path, writer)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, reader.Close()) })

	count, err := ReadSnapshot(t.Context(), reader, "Test", 0, func(tx *sql.Tx) (int, error) {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM samples`).Scan(&n); err != nil {
			return 0, err
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if _, err := writer.ExecContext(ctx, `INSERT INTO samples VALUES (1)`); err != nil {
			return 0, err
		}
		err := tx.QueryRow(`SELECT count(*) FROM samples`).Scan(&n)
		return n, err
	})
	require.NoError(t, err)
	require.Zero(t, count)
	require.NoError(t, reader.QueryRow(`SELECT count(*) FROM samples`).Scan(&count))
	require.Equal(t, 1, count)
}

func TestReadPool_MissingDatabaseIsNotCreated(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.db")
	_, err := OpenReadPool(path, nil)
	require.Error(t, err)
	_, err = os.Stat(path)
	require.ErrorIs(t, err, os.ErrNotExist)
}
