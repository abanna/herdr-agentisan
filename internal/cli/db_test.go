package cli_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/store"
)

func TestDBCommands(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	ctx := cli.WithLookupEnv(t.Context(), e.lookup(nil))
	p, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(p.Dir, 0o700))
	db, err := store.Open(ctx, p.DB)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	var copies []string
	for range 2 {
		out, err := runCtx(ctx, "db", "backup")
		require.NoError(t, err)
		require.Contains(t, out, p.Dir)
		require.Contains(t, out, "sqlite3")
		copies = append(copies, strings.TrimSpace(strings.SplitN(out, "backup: ", 2)[1]))
	}
	require.NoError(t, os.WriteFile(filepath.Join(p.Dir, "backup-broken.db"), []byte("broken"), 0o600))
	out, err := runCtx(ctx, "db", "list")
	require.NoError(t, err)
	require.Contains(t, out, "unreadable")
	require.Contains(t, out, copies[0])
	require.Contains(t, out, copies[1])
	require.Less(t, strings.Index(out, copies[1]), strings.Index(out, copies[0]))
	require.Equal(t, 2, strings.Count(out, fmt.Sprintf("bytes  schema %d", store.SchemaVersion())))
	require.Contains(t, out, "backup-broken.db")
}
