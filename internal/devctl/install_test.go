package devctl_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// Each case gets its own terminal, SQLite database and fake commands. No
// credentials, socket, collector or developer PATH pass into the fixture.
func TestReleaseInstaller(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{
		"install", "warming", "stale-link", "interrupt", "quit", "hangup", "terminate", "no-trial",
		"usage", "commit", "not-quiet", "no-terminal", "early-yes", "cancel", "empty-marker", "damaged-marker",
		"second-server", "concurrent", "missing-config", "missing-program", "offline", "draft", "download",
		"release-proof", "asset-proof", "build-proof", "checksum", "archive", "stamp", "stale", "integrity",
		"full-before", "stop-error", "cold", "arrival", "start", "link", "column", "locked", "query",
		"exposed", "late-socket", "late-use", "old-fails", "wrong-commit", "wrong-version", "publish",
		"used", "row-workers", "row-messages", "row-handoffs", "row-board_marks", "row-board_posts", "row-send_origins",
		"lost-watch", "stop-again", "watch-error", "marker", "broken-health", "missing-table", "deleted",
		"missing-release-tool", "old-path", "wrong-socket", "failed-trial", "unknown",
		"stop-timeout", "stop-late", "stop-late-second", "stop-late-rerun", "arrival-old-fails", "full-restore",
	} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			cmd := exec.CommandContext(t.Context(), "/usr/bin/python3", "-I", "tests/install/check.py", home, scenario)
			cmd.Env = []string{
				"HOME=" + home, "PATH=/usr/bin:/bin", "TMPDIR=" + home,
				"HERDR_SOCKET_PATH=" + filepath.Join(home, "h.sock"),
				"HERDR_PLUGIN_STATE_DIR=" + filepath.Join(home, "state"),
				"HERDR_PLUGIN_CONFIG_DIR=" + filepath.Join(home, "config"),
			}
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)
		})
	}
}
