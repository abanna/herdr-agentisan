package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/testtmp"
)

// helperEnv switches the test binary into a helper process: ExecSpawn
// re-execs it the way `daemon start` execs `daemon run`.
const helperEnv = "DAEMON_TEST_HELPER"

func TestMain(m *testing.M) {
	switch os.Getenv(helperEnv) {
	case "":
		testtmp.Use()
		os.Exit(runTests(m))
	case "identity":
		helperIdentity()
	case "exit3":
		os.Exit(3)
	case "hold":
		helperHold()
	case "modes":
		helperModes()
	case "dispatch":
		helperDispatch()
	default:
		fmt.Fprintln(os.Stderr, "unknown helper", os.Getenv(helperEnv))
		os.Exit(2)
	}
}

// runTests runs m with template, the state.db run gives each in-process
// daemon (seedStore), migrated once for the binary, and removes it after.
func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "tpl")
	if err != nil {
		fmt.Fprintln(os.Stderr, "template state.db:", err)
		return 1
	}
	defer os.RemoveAll(dir) //nolint:errcheck // the binary's own temp dir
	template = filepath.Join(dir, "state.db")
	st, err := store.Open(context.Background(), template)
	if err == nil {
		err = st.Close()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "template state.db:", err)
		return 1
	}
	return m.Run()
}

// helperIdentity writes what the spawned process sees of itself to the file
// DAEMON_TEST_OUT names: pid, session, process group and where its stdio
// points.
func helperIdentity() {
	out := map[string]any{"pid": os.Getpid(), "sid": sessionOf("self"), "pgid": syscall.Getpgrp(), "marker": os.Getenv("DAEMON_TEST_MARKER")}
	for fd := range 3 {
		target, _ := os.Readlink("/proc/self/fd/" + strconv.Itoa(fd))
		out["fd"+strconv.Itoa(fd)] = target
	}
	raw, _ := json.Marshal(out)
	_ = os.WriteFile(os.Getenv("DAEMON_TEST_OUT"), raw, 0o600)
	os.Exit(0)
}

// helperHold runs until the file DAEMON_TEST_RELEASE names exists, then
// exits 0: a daemon that is still running. It gives up after a minute, so a
// failed test leaves nothing behind for long.
func helperHold() {
	release := os.Getenv("DAEMON_TEST_RELEASE")
	for deadline := time.Now().Add(time.Minute); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(release); err == nil {
			os.Exit(0)
		}
	}
	os.Exit(9)
}

// helperModes runs a daemon under umask 000 against a minimal herdr and
// reports the permissions of everything it created. umask is process-wide,
// which is why this runs in its own process.
func helperModes() {
	syscall.Umask(0)
	root := os.Getenv("DAEMON_TEST_DIR")
	stateDir := filepath.Join(root, "state") // Run creates it
	herdrSock := filepath.Join(root, "h.sock")
	ln, err := net.Listen("unix", herdrSock)
	if err != nil {
		os.Exit(4)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			var req struct {
				ID string `json:"id"`
			}
			_ = json.NewDecoder(conn).Decode(&req)
			_, _ = fmt.Fprintf(conn, `{"id":%q,"result":{"type":"pong","version":"0.9.3","protocol":22}}`+"\n", req.ID)
			_ = conn.Close()
		}
	}()

	p, err := daemon.PathsFor(stateDir, herdrSock)
	if err != nil {
		os.Exit(5)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Options{
			StateDir: stateDir, HerdrSocket: herdrSock, Herdr: herdr.Client{SocketPath: herdrSock},
			LockWait: time.Second, Poll: 20 * time.Millisecond, Logger: zerolog.Nop(),
		})
	}()
	// ready, as for a daemon in the test process: this one opens a fresh
	// state.db too, whose migrations fsync. Under the package's own disk load
	// that has outlasted a literal 5 s, stalled in fsync (NERD-5335).
	deadline := time.Now().Add(ready)
	for {
		if _, err := daemon.Health(ctx, p.Socket); err == nil {
			break
		}
		select {
		case err := <-done:
			fmt.Fprintln(os.Stderr, "the daemon stopped before it answered health:", err)
			os.Exit(8)
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			fmt.Fprintln(os.Stderr, "the daemon never answered health within", ready)
			os.Exit(6)
		}
	}
	w, err := daemon.NewLogWriter(p.Log, 100)
	if err != nil {
		os.Exit(7)
	}
	_ = w.Close()

	modes := map[string]string{}
	for name, path := range map[string]string{
		"dir": stateDir, "server dir": p.Dir, "lock": p.Lock, "socket": p.Socket, "log": p.Log,
		"state.db": p.DB, "state.db-wal": p.DB + "-wal", "state.db-shm": p.DB + "-shm",
	} {
		st, err := os.Stat(path)
		if err != nil {
			modes[name] = "missing"
			continue
		}
		modes[name] = fmt.Sprintf("%o", st.Mode().Perm())
	}
	cancel()
	<-done
	raw, _ := json.Marshal(modes)
	_, _ = os.Stdout.Write(raw)
	os.Exit(0)
}

// sessionOf reads a process's session id (field 6 of /proc/<pid>/stat,
// index 3 after the comm field's last ')'), or -1.
func sessionOf(pid string) int {
	raw, err := os.ReadFile("/proc/" + pid + "/stat")
	if err != nil {
		return -1
	}
	fields := strings.Fields(string(raw[strings.LastIndexByte(string(raw), ')')+1:]))
	if len(fields) < 4 {
		return -1
	}
	sid, err := strconv.Atoi(fields[3])
	if err != nil {
		return -1
	}
	return sid
}

func selfExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	return exe
}

// TestExecSpawnDetaches: the spawned daemon is its own session leader with no
// terminal and stdio on /dev/null, and inherits the environment: the
// statusline-style background job of `daemon start` must not tie it to the
// shell or pane that started it.
func TestExecSpawnDetaches(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads sessions and fds from /proc")
	}
	out := filepath.Join(t.TempDir(), "out.json")
	t.Setenv(helperEnv, "identity")
	t.Setenv("DAEMON_TEST_OUT", out)
	t.Setenv("DAEMON_TEST_MARKER", "inherited")

	spawned, err := daemon.ExecSpawn(selfExe(t))(t.Context())
	require.NoError(t, err)
	pid := spawned.PID
	require.Positive(t, pid)

	var got map[string]any
	require.Eventually(t, func() bool {
		raw, err := os.ReadFile(out)
		return err == nil && json.Unmarshal(raw, &got) == nil
	}, 5*time.Second, 10*time.Millisecond)

	mySid := sessionOf("self")
	require.Positive(t, mySid)
	assert.EqualValues(t, pid, got["pid"])
	assert.EqualValues(t, pid, got["sid"], "setsid: the daemon leads its own session")
	assert.EqualValues(t, pid, got["pgid"])
	assert.NotEqualValues(t, mySid, got["sid"])
	assert.Equal(t, "inherited", got["marker"])
	for fd := range 3 {
		assert.Equal(t, os.DevNull, got["fd"+strconv.Itoa(fd)], "fd %d", fd)
	}
}

// TestExecSpawnFailures: a binary that cannot start is an error before any
// child exists; one that starts and exits non-zero is not ExecSpawn's error,
// but its Exited closes, which Start reads as the daemon gone (A48).
func TestExecSpawnFailures(t *testing.T) {
	t.Run("missing binary", func(t *testing.T) {
		t.Parallel()
		_, err := daemon.ExecSpawn(filepath.Join(t.TempDir(), "absent"))(t.Context())
		require.Error(t, err)
	})
	t.Run("not executable", func(t *testing.T) {
		t.Parallel()
		p := filepath.Join(t.TempDir(), "plain")
		require.NoError(t, os.WriteFile(p, []byte("#!/bin/sh\n"), 0o600))
		_, err := daemon.ExecSpawn(p)(t.Context())
		require.Error(t, err)
	})
	t.Run("a child that exits non-zero still spawned", func(t *testing.T) {
		t.Setenv(helperEnv, "exit3")
		spawned, err := daemon.ExecSpawn(selfExe(t))(t.Context())
		require.NoError(t, err)
		assert.Positive(t, spawned.PID)
		select {
		case <-spawned.Exited:
		case <-time.After(ready):
			t.Fatal("Exited never closed for a child that exited")
		}
	})
}

// TestExecSpawnExitedFollowsTheChild: Exited stays open while the daemon runs
// and closes once it exits, so Start neither gives up on a daemon still
// starting nor waits on one that is gone (A48).
func TestExecSpawnExitedFollowsTheChild(t *testing.T) {
	release := filepath.Join(t.TempDir(), "release")
	t.Setenv(helperEnv, "hold")
	t.Setenv("DAEMON_TEST_RELEASE", release)
	spawned, err := daemon.ExecSpawn(selfExe(t))(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.WriteFile(release, nil, 0o600) })

	select {
	case <-spawned.Exited:
		t.Fatal("Exited closed while the child still runs")
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, syscall.Kill(spawned.PID, 0), "the child runs")
	require.NoError(t, os.WriteFile(release, nil, 0o600))
	select {
	case <-spawned.Exited:
	case <-time.After(ready):
		t.Fatal("Exited never closed after the child exited")
	}
}

// TestCreatedFilesKeepTheirModesUnderAnyUmask: the daemon creates its state
// dir 0700 and its lock, socket and log 0600, so a permissive umask cannot
// open them to other local users.
func TestCreatedFilesKeepTheirModesUnderAnyUmask(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "dm")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	cmd := execHelper(t, "modes", "DAEMON_TEST_DIR="+dir)
	raw, err := cmd.Output()
	if exit, ok := errors.AsType[*exitError](err); ok {
		t.Fatalf("helper failed: %v: %s", err, exit.Stderr)
	}
	require.NoError(t, err, "helper failed")
	var modes map[string]string
	require.NoError(t, json.Unmarshal(raw, &modes))
	assert.Equal(t, map[string]string{
		"dir": "700", "server dir": "700", "lock": "600", "socket": "600", "log": "600",
		"state.db": "600", "state.db-wal": "600", "state.db-shm": "600",
	}, modes)
}

func execHelper(t *testing.T, mode string, env ...string) *execCmd {
	t.Helper()
	c := newExecCmd(t.Context(), selfExe(t))
	c.Env = append(append(os.Environ(), helperEnv+"="+mode), env...)
	c.Env = filterEnv(c.Env, "DAEMON_TEST_OUT")
	return c
}

func filterEnv(env []string, drop string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, drop+"=") {
			out = append(out, kv)
		}
	}
	return out
}
