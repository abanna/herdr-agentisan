//go:build linux

package report_test

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/abanna/herdr-agentisan/internal/report"
)

// TestSystemHasChildren (GitHub #217): the kernel's reader sees a shell's
// child in any state, a stopped one included, as a suspended job is, and
// none for a process with none; each on a terminal, as a pane's shell is.
// One whose stdin is not a terminal reads busy too (V2): a script fed in.
// The test process is a subreaper, so an orphan would be its own zombie:
// cleanup kills the stopped child, the shell's wait reaps it, and it is gone.
func TestSystemHasChildren(t *testing.T) {
	t.Parallel()
	require.NoError(t, unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0))
	has := report.SystemHasChildren()
	shell := exec.Command("sh", "-c", "sleep 30 & kill -STOP $!; echo $!; wait")
	out, err := shell.StdoutPipe()
	require.NoError(t, err)
	lone, piped := exec.Command("sleep", "30"), exec.Command("sleep", "30")
	shell.Stdin, lone.Stdin = openPTS(t), openPTS(t)
	for _, c := range []*exec.Cmd{lone, piped, shell} {
		require.NoError(t, c.Start())
		t.Cleanup(func() { _ = c.Process.Kill(); _ = c.Wait() })
	}
	var stopped int
	_, err = fmt.Fscan(out, &stopped)
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, syscall.Kill(stopped, syscall.SIGKILL))
		assert.NoError(t, shell.Wait(), "the shell's wait reaps its child")
		assert.ErrorIs(t, syscall.Kill(stopped, 0), syscall.ESRCH, "no zombie left")
	})
	got, err := has(shell.Process.Pid)
	require.NoError(t, err)
	assert.True(t, got, "a stopped child")
	got, err = has(lone.Process.Pid)
	require.NoError(t, err)
	assert.False(t, got, "sleep has none, on a terminal")
	got, err = has(piped.Process.Pid)
	require.NoError(t, err)
	assert.True(t, got, "stdin not a terminal")
}

// openPTS opens a pseudo-terminal's replica, which CI has none of its own.
func openPTS(t *testing.T) *os.File {
	t.Helper()
	ptm, err := os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ptm.Close() })
	n, err := unix.IoctlGetInt(int(ptm.Fd()), unix.TIOCGPTN)
	require.NoError(t, err)
	require.NoError(t, unix.IoctlSetPointerInt(int(ptm.Fd()), unix.TIOCSPTLCK, 0))
	pts, err := os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pts.Close() })
	return pts
}
