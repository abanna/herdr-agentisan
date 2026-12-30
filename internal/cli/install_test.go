package cli_test

import (
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
)

func TestInstallBeforeLink(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	p, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(p.Dir, 0o700))
	require.NoError(t, os.WriteFile(p.DB, []byte("broken"), 0o600))
	_, err = runCtx(daemonCtx(t, e, nil, &bytes.Buffer{}), "install")
	require.ErrorContains(t, err, "backup")
	files, err := os.ReadDir(p.Dir)
	require.NoError(t, err)
	require.Len(t, files, 1)
}
