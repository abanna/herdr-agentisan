//go:build unix

package settings_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/settings"
)

// claude records a project by the directory it runs in, symlinks resolved.
func TestCheckPluginSymlinkedRepo(t *testing.T) {
	repo, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(repo, link))
	pluginCLI(t, repo)
	t.Setenv("REPLY", fmt.Sprintf(`[{"id":"agentisan-skills@nerds-run","scope":"local","projectPath":%q,"enabled":true}]`, repo))
	assert.NoError(t, settings.CheckPlugin(link, "", nil))
}

// The real CLIs start processes of their own, which hold stdout: the time
// limit kills them all, not the launcher alone.
func TestCheckPluginTimeoutKillsChildren(t *testing.T) {
	repo, bin := t.TempDir(), t.TempDir()
	pid := filepath.Join(bin, "child")
	t.Setenv("PATH", bin)
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n/bin/sleep 30 &\necho $! >"+pid+"\nwait\n"), 0o700))
	start := time.Now()
	require.ErrorContains(t, settings.CheckPlugin(repo, "", nil), "timed out")
	assert.Less(t, time.Since(start), 10*time.Second)
	raw, err := os.ReadFile(pid)
	require.NoError(t, err)
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	assert.Eventually(t, func() bool {
		stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", child))
		return err != nil || strings.Contains(string(stat), ") Z ")
	}, 5*time.Second, 10*time.Millisecond, "the child outlived the time limit")
}
