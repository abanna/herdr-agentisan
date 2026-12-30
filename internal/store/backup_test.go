package store_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/store"
)

func TestBackupLive(t *testing.T) {
	t.Parallel()
	db := dbPath(t)
	open(t, db)
	live := raw(t, db)
	_, err := live.ExecContext(t.Context(), "CREATE TABLE trial(body TEXT); INSERT INTO trial VALUES ('first')")
	require.NoError(t, err)
	tx, err := live.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer tx.Rollback() //nolint:errcheck // rollback after commit is harmless
	_, err = tx.ExecContext(t.Context(), "INSERT INTO trial VALUES ('later')")
	require.NoError(t, err)
	first, err := store.Backup(t.Context(), db)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())
	second, err := store.Backup(t.Context(), db)
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	for file, count := range map[string]int{first: 1, second: 2, db: 2} {
		v, err := store.Layout(t.Context(), file)
		require.NoError(t, err)
		require.Equal(t, store.SchemaVersion(), v)
		var n int
		require.NoError(t, raw(t, file).QueryRowContext(t.Context(), "SELECT count(*) FROM trial").Scan(&n))
		require.Equal(t, count, n)
		if file != db {
			info, err := os.Stat(file)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
		}
	}
}

func TestBackupRefusesDamage(t *testing.T) {
	t.Parallel()
	db := dbPath(t)
	_, err := store.Backup(t.Context(), db)
	require.Error(t, err)
	require.NoFileExists(t, db)
	require.NoError(t, os.WriteFile(db, []byte("damaged"), 0o600))
	_, err = store.Backup(t.Context(), db)
	require.Error(t, err)
	files, err := os.ReadDir(filepath.Dir(db))
	require.NoError(t, err)
	require.Len(t, files, 1)
}
