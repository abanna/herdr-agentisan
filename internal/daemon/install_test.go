package daemon_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
)

// Check that a linked but unconfirmed build cannot migrate the server's
// actual DB via the startup hook, even after herdr itself restarts.
func TestPendingInstallBlocksStartup(t *testing.T) {
	t.Parallel()
	dir := shortDir(t)
	require.NoError(t, os.Mkdir(filepath.Join(dir, "pending"), 0o700))
	h := newHerdr(t, 22)
	o := daemon.Options{StateDir: shortDir(t), HerdrSocket: h.path, Team: &daemon.TeamOptions{Binary: filepath.Join(dir, "herdr-agentisan")}}
	_, err := daemon.Start(t.Context(), o)
	require.ErrorIs(t, err, daemon.ErrInstall)
}

func TestRebuiltCheckout(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	binary := filepath.Join(dir, "herdr-agentisan")
	require.NoError(t, os.WriteFile(binary, []byte("old"), 0o600))
	original, err := os.Stat(binary)
	require.NoError(t, err)
	require.True(t, daemon.SameBuild(binary, original))
	other := filepath.Join(dir, "rebuilt")
	require.NoError(t, os.WriteFile(other, []byte("new"), 0o600))
	require.NoError(t, os.Rename(other, binary))
	require.False(t, daemon.SameBuild(binary, original))
	require.False(t, daemon.SameBuild(binary+" (deleted)", original))
}
