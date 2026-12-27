package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/config"
	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/logging"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// ready bounds how long a test waits for an in-process daemon to come up or
// stop: the daemon's own bounds, its ping's (herdr.CallTimeout) and its
// store's waits (store.BusyTimeout). A fresh state.db costs ten fsyncs,
// which take seconds on a runner whose disk other suites keep busy, so a
// literal few seconds flakes there. A ready daemon ends every wait at once.
// On Linux the tests' state is on tmpfs (testtmp, NERD-5503), where those
// fsyncs wait on no disk; ready stays for a host without one, or a run that
// opts out.
//
// TestDaemonRunFindsGhOnItsPATH waits for its daemon's first GitHub
// collection after the daemon serves (awaitDaemon), so its start and that
// wait each get ready (NERD-5366). With its start forced to 7 s and its
// collection to 4 s after it serves, it failed 3 of 3 subtests timing from
// the start and passes 3 of 3 from serving. A new wait for what a daemon
// does once it serves should wait for it to serve first, as
// TestDaemonRunPushesTeam's push does too (QA #77, F-5).
// It assumes memory headroom: capped at 150 MiB, against the run's 217 MiB
// peak uncapped (30k major page faults), 7 other tests here failed, while
// this one's daemons reached their collection within 0.4 s of their start.
const ready = herdr.CallTimeout + store.BusyTimeout

// daemonEnv is a herdr server plus a plugin state directory, both scratch:
// a daemon test never touches the developer's herdr or state.
type daemonEnv struct {
	herdrSock string
	stateDir  string
}

func newDaemonEnv(t *testing.T) daemonEnv {
	t.Helper()
	return newDaemonEnvWith(t, func(herdrtest.Request) herdrtest.Reply {
		return herdrtest.Reply{Result: map[string]any{"type": "pong", "version": "0.9.3", "protocol": 22}}
	})
}

// newDaemonEnvWith is newDaemonEnv with a herdr that answers h.
func newDaemonEnvWith(t *testing.T, h herdrtest.Handler) daemonEnv {
	t.Helper()
	dir, err := os.MkdirTemp("", "dc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e := daemonEnv{herdrSock: filepath.Join(dir, "h.sock"), stateDir: filepath.Join(dir, "state")}
	herdrtest.StartAt(t, e.herdrSock, h)
	return e
}

func (e daemonEnv) lookup(extra map[string]string) func(string) (string, bool) {
	env := map[string]string{"HERDR_SOCKET_PATH": e.herdrSock, "HERDR_PLUGIN_STATE_DIR": e.stateDir}
	maps.Copy(env, extra)
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

// inProcess runs every daemon the commands spawn in this process, and stops
// it when the commands signal it. Its spawn returns once the daemon it
// started answers health, or exits, within ready: `daemon start` then waits
// its own DefaultStartWait for a daemon that is already up, so what a test
// checks is the command, not how fast the runner's disk syncs a fresh store.
type inProcess struct {
	t      *testing.T
	e      daemonEnv
	mu     sync.Mutex
	cancel map[int]context.CancelFunc
	runs   int
}

func (p *inProcess) hooks() daemon.Hooks {
	return daemon.Hooks{
		Spawn: func(context.Context) (daemon.Spawned, error) {
			ctx, cancel := context.WithCancel(p.t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				err := daemon.Run(ctx, daemon.Options{
					StateDir: p.e.stateDir, HerdrSocket: p.e.herdrSock, Herdr: herdr.Client{SocketPath: p.e.herdrSock},
					LockWait: time.Second, Poll: 20 * time.Millisecond, Logger: zerolog.Nop(),
					Hooks: daemon.Hooks{StartTime: func(int) (uint64, error) { return 9, nil }},
				})
				if err != nil && !errors.Is(err, daemon.ErrAlreadyRunning) {
					p.t.Errorf("in-process daemon: %v", err)
				}
			}()
			p.t.Cleanup(func() { cancel(); <-done })
			awaitDaemon(p.t, p.e, done)
			p.mu.Lock()
			defer p.mu.Unlock()
			p.runs++
			p.cancel[os.Getpid()] = cancel
			return daemon.Spawned{PID: os.Getpid(), Exited: done}, nil
		},
		Signal: func(pid int) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			if c, ok := p.cancel[pid]; ok {
				c()
				delete(p.cancel, pid)
			}
			return nil
		},
		StartTime: func(int) (uint64, error) { return 9, nil },
	}
}

// awaitDaemon waits, up to ready, until the daemon of e's herdr answers
// health or the run that was to start it has ended.
func awaitDaemon(t *testing.T, e daemonEnv, done <-chan struct{}) {
	t.Helper()
	paths, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	if err != nil {
		return // the command reports it
	}
	deadline := time.Now().Add(ready)
	for time.Now().Before(deadline) {
		if _, err := daemon.Health(t.Context(), paths.Socket); err == nil {
			return
		}
		select {
		case <-done:
			return
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func daemonCtx(t *testing.T, e daemonEnv, p *inProcess, logs *bytes.Buffer) context.Context {
	t.Helper()
	logger, err := logging.New(logs, "debug", "json")
	require.NoError(t, err)
	ctx := logging.Into(t.Context(), logger)
	ctx = config.Into(ctx, config.Config{DaemonLockWait: time.Second})
	ctx = cli.WithLookupEnv(ctx, e.lookup(nil))
	if p != nil {
		ctx = cli.WithDaemonHooks(ctx, p.hooks())
	}
	return ctx
}

// TestDaemonLifecycleCommands drives the commands the startup hook and the
// daemon-restart action run, in order, against one scratch herdr.
func TestDaemonLifecycleCommands(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	p := &inProcess{t: t, e: e, cancel: map[int]context.CancelFunc{}}
	var logs bytes.Buffer
	ctx := daemonCtx(t, e, p, &logs)

	out, err := runCtx(ctx, "daemon", "start")
	require.NoError(t, err)
	assert.Regexp(t, spawnedLine, out)

	out, err = runCtx(ctx, "daemon", "start")
	require.NoError(t, err)
	assert.Contains(t, out, "already running")

	out, err = runCtx(ctx, "daemon", "health", "--json")
	require.NoError(t, err)
	var info daemon.HealthInfo
	require.NoError(t, json.Unmarshal([]byte(out), &info))
	assert.Equal(t, os.Getpid(), info.PID)
	assert.EqualValues(t, 22, info.HerdrProtocol)
	assert.Equal(t, 14, info.StoreVersion)

	out, err = runCtx(ctx, "daemon", "restart")
	require.NoError(t, err)
	assert.Regexp(t, `(?m)^daemon stopped$`, out)
	assert.Regexp(t, spawnedLine, out, "the restart's start spawned a daemon")

	out, err = runCtx(ctx, "daemon", "stop")
	require.NoError(t, err)
	assert.Contains(t, out, "daemon stopped")

	out, err = runCtx(ctx, "daemon", "stop")
	require.NoError(t, err, "stopping a stopped daemon is done, not failed")
	assert.Contains(t, out, "no daemon running")

	out, err = runCtx(ctx, "daemon", "restart")
	require.NoError(t, err, "restart starts a daemon that was not running")
	assert.Regexp(t, `(?m)^no daemon running$`, out)
	assert.Regexp(t, spawnedLine, out, "the restart's start spawned a daemon")
	assert.Equal(t, 3, p.runs, "start, restart and restart each spawned once; the second start did not")
}

// worktreeContext is HERDR_PLUGIN_CONTEXT_JSON as herdr 0.9.5 writes it when
// the active workspace belongs to one of herdr's own worktree groups: worktree
// is an object there (herdr's src/api/schema/workspaces.rs,
// WorkspaceWorktreeInfo). Any other workspace sends no worktree key.
const worktreeContext = `{"workspace_id":"w1","workspace_label":"issue","workspace_cwd":"/repo/herdr-issue","worktree":{"repo_key":"repo-key","repo_name":"herdr","repo_root":"/repo/herdr","checkout_path":"/repo/herdr-issue","is_linked_worktree":true},"tab_id":"w1:t1","focused_pane_id":"w1:p1","focused_pane_status":"working","invocation_source":"keybinding"}`

// TestCommandsRunInAWorktreeWorkspace: the commands herdr runs with a plugin
// context do their whole job in a workspace of a herdr worktree group (#317).
// The startup hook's daemon start is one of them: failing there, no team on
// that herdr has a daemon.
func TestCommandsRunInAWorktreeWorkspace(t *testing.T) {
	t.Parallel()
	inWorktree := map[string]string{"HERDR_PLUGIN_CONTEXT_JSON": worktreeContext}

	t.Run("ping", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnvWith(t, toastReply(true, "shown"))
		out, err := runCtx(cli.WithLookupEnv(t.Context(), e.lookup(inWorktree)), "action", "ping")
		require.NoError(t, err)
		assert.Contains(t, out, "notification shown")
	})
	t.Run("back", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		fakeDaemon(t, e, `{"ok":true,"data":{"to":"w1:p1","from":"w1:p2"}}`)
		out, err := runCtx(cli.WithLookupEnv(t.Context(), e.lookup(inWorktree)), "back")
		require.NoError(t, err)
		assert.Equal(t, "back to w1:p1 from w1:p2\n", out)
	})
	t.Run("daemon start", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		var logs bytes.Buffer
		ctx := daemonCtx(t, e, &inProcess{t: t, e: e, cancel: map[int]context.CancelFunc{}}, &logs)
		out, err := runCtx(cli.WithLookupEnv(ctx, e.lookup(inWorktree)), "daemon", "start")
		require.NoError(t, err)
		assert.Regexp(t, spawnedLine, out)
	})
	t.Run("daemon health", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		var logs bytes.Buffer
		ctx := daemonCtx(t, e, &inProcess{t: t, e: e, cancel: map[int]context.CancelFunc{}}, &logs)
		_, err := runCtx(ctx, "daemon", "start")
		require.NoError(t, err, "started outside the worktree group, so only health is under test")
		out, err := runCtx(cli.WithLookupEnv(ctx, e.lookup(inWorktree)), "daemon", "health")
		require.NoError(t, err)
		assert.Contains(t, out, "protocol 22")
	})
}

// spawnedLine is the line a start prints for a daemon it spawned that
// answers health. A stop's "no daemon running" holds "daemon running", and a
// start that found the lock held prints "daemon already running": neither
// is this line, so a restart that spawned nothing fails at its own step
// (QA debt Draft 8).
var spawnedLine = regexp.MustCompile(`(?m)^daemon running \(pid \d+\)$`)

// TestDaemonHealthHelpSaysNoEnvelope: the team commands answer --json in an
// {ok, data} envelope and health does not, so its help says so (#362).
func TestDaemonHealthHelpSaysNoEnvelope(t *testing.T) {
	t.Parallel()
	out, err := runCtx(t.Context(), "daemon", "health", "--help")
	require.NoError(t, err)
	assert.Contains(t, strings.Join(strings.Fields(out), " "), "no {ok, data} envelope")
}

// TestDaemonHealthText: the human form names the pid, the herdr protocol, the
// socket and the state database's schema version and focus rows.
func TestDaemonHealthText(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	p := &inProcess{t: t, e: e, cancel: map[int]context.CancelFunc{}}
	var logs bytes.Buffer
	ctx := daemonCtx(t, e, p, &logs)
	_, err := runCtx(ctx, "daemon", "start")
	require.NoError(t, err)

	out, err := runCtx(ctx, "daemon", "health")
	require.NoError(t, err)
	assert.Contains(t, out, "pid")
	assert.Contains(t, out, "protocol 22")
	assert.Contains(t, out, "state schema 14, 0 focus rows")
}

// TestDaemonCommandsFailClearly: what each command reports when it cannot do
// its job. Every failure is an error, never a silent exit 0.
func TestDaemonCommandsFailClearly(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		args []string
		env  func(e daemonEnv) map[string]string
		want string
	}{
		"health with no daemon": {args: []string{"daemon", "health"}, want: "no daemon"},
		"no state dir": {
			args: []string{"daemon", "start"},
			env:  func(daemonEnv) map[string]string { return map[string]string{"HERDR_PLUGIN_STATE_DIR": ""} },
			want: "HERDR_PLUGIN_STATE_DIR",
		},
		"no herdr": {
			args: []string{"daemon", "start"},
			env:  func(daemonEnv) map[string]string { return map[string]string{"HERDR_SOCKET_PATH": ""} },
			want: "HERDR_SOCKET_PATH",
		},
		"unknown subcommand": {args: []string{"daemon", "bogus"}, want: "bogus"},
		"bare group":         {args: []string{"daemon"}, want: "subcommand"},
		"positional args":    {args: []string{"daemon", "start", "now"}, want: "now"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			var logs bytes.Buffer
			ctx := daemonCtx(t, e, &inProcess{t: t, e: e, cancel: map[int]context.CancelFunc{}}, &logs)
			if tc.env != nil {
				ctx = cli.WithLookupEnv(ctx, e.lookup(tc.env(e)))
			}
			_, err := runCtx(ctx, tc.args...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// TestDaemonStartReportsADaemonThatExited: a spawned daemon that exits before
// it answers health fails `daemon start` and `daemon restart`, naming the log
// that says why, so herdr's plugin log records the start as failed (A48).
func TestDaemonStartReportsADaemonThatExited(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"daemon", "start"}, {"daemon", "restart"}} {
		t.Run(args[1], func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			var logs bytes.Buffer
			gone := make(chan struct{})
			close(gone)
			ctx := cli.WithDaemonHooks(daemonCtx(t, e, nil, &logs), daemon.Hooks{
				Spawn: func(context.Context) (daemon.Spawned, error) {
					return daemon.Spawned{PID: 4242, Exited: gone}, nil
				},
				StartTime: func(int) (uint64, error) { return 9, nil },
			})
			paths, err := daemon.PathsFor(e.stateDir, e.herdrSock)
			require.NoError(t, err)

			out, err := runCtx(ctx, args...)
			require.ErrorIs(t, err, daemon.ErrDaemonExited)
			assert.Contains(t, err.Error(), "pid 4242")
			assert.Contains(t, err.Error(), paths.Log)
			assert.NotContains(t, out, "(pid", "nothing reported as running or starting")
		})
	}
}

// TestRenderStart: what `daemon start` says for each outcome, among them
// the two a test cannot reach without waiting out DefaultStartWait.
func TestRenderStart(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		res  daemon.StartResult
		want string
	}{
		"started":                   {daemon.StartResult{PID: 7, Healthy: true}, "daemon running (pid 7)\n"},
		"already running":           {daemon.StartResult{PID: 7, AlreadyRunning: true, Healthy: true}, "daemon already running (pid 7)\n"},
		"still starting":            {daemon.StartResult{PID: 7}, "daemon starting (pid 7) but not answering health yet; see /s/daemon.log\n"},
		"already running, starting": {daemon.StartResult{PID: 7, AlreadyRunning: true}, "daemon already running (pid 7) but still starting, not answering health yet; see /s/daemon.log\n"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			require.NoError(t, cli.RenderStart(&out, tc.res, "/s/daemon.log"))
			assert.Equal(t, tc.want, out.String())
		})
	}
}

// TestDaemonStateDirFlag: by hand, outside herdr, the state directory comes
// from --state-dir.
func TestDaemonStateDirFlag(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	p := &inProcess{t: t, e: e, cancel: map[int]context.CancelFunc{}}
	var logs bytes.Buffer
	ctx := daemonCtx(t, e, p, &logs)
	_, err := runCtx(ctx, "daemon", "start")
	require.NoError(t, err)

	ctx = cli.WithLookupEnv(ctx, e.lookup(map[string]string{"HERDR_PLUGIN_STATE_DIR": ""}))
	out, err := runCtx(ctx, "daemon", "health", "--state-dir", e.stateDir)
	require.NoError(t, err)
	assert.Contains(t, out, "protocol 22")
}

// TestDaemonRunLogsToItsCappedFile: `daemon run` is the daemon itself. It logs
// to daemon.log in the state directory, exits 0 when a daemon of this herdr is
// already running, and stops cleanly when its context ends.
func TestDaemonRunLogsToItsCappedFile(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(daemonCtx(t, e, nil, &logs))
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, err := runCtx(ctx, "daemon", "run")
		done <- err
	}()
	paths, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := daemon.Health(t.Context(), paths.Socket)
		return err == nil
	}, ready, 10*time.Millisecond)

	out, err := runCtx(daemonCtx(t, e, nil, &logs), "daemon", "run")
	require.NoError(t, err, "a second run for the same herdr exits 0")
	assert.Empty(t, out)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(ready):
		t.Fatal("daemon run did not stop")
	}
	raw, err := os.ReadFile(paths.Log)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "daemon running")
	assert.Contains(t, string(raw), "already running")
}

// TestDaemonRunRefusesAnUnverifiedProtocol is the pin through the command,
// and the override through configuration (HERDR_AGENTISAN_ALLOW_UNVERIFIED).
func TestDaemonRunRefusesAnUnverifiedProtocol(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "dc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e := daemonEnv{herdrSock: filepath.Join(dir, "h.sock"), stateDir: filepath.Join(dir, "state")}
	var pings atomic.Int32
	subscribed := make(chan struct{})
	markSubscribed := sync.OnceFunc(func() { close(subscribed) })
	herdrtest.StartAt(t, e.herdrSock, func(req herdrtest.Request) herdrtest.Reply {
		switch req.Method {
		case "ping":
			pings.Add(1)
		case "events.subscribe":
			markSubscribed()
		}
		return herdrtest.Reply{Result: map[string]any{"type": "pong", "version": "0.10.0", "protocol": 23}}
	})
	var logs bytes.Buffer

	_, err = runCtx(daemonCtx(t, e, nil, &logs), "daemon", "run")
	require.ErrorIs(t, err, daemon.ErrUnverifiedProtocol)

	// Use a fresh lock: a child forked by a parallel test can briefly retain
	// the refused run's flock while its recorded PID is still this process.
	e.stateDir = filepath.Join(dir, "allow")
	paths, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(config.Into(daemonCtx(t, e, nil, &logs),
		config.Config{DaemonLockWait: time.Second, AllowUnverified: true}))
	var runErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, runErr = runCtx(ctx, "daemon", "run")
	}()
	defer func() {
		cancel()
		select {
		case <-done:
			if t.Failed() {
				t.Logf("override daemon exit error: %v", runErr)
			} else {
				assert.NoError(t, runErr, "override daemon shutdown")
			}
		case <-time.After(ready):
			t.Error("override daemon did not stop after cancellation")
		}

		if t.Failed() {
			raw, err := os.ReadFile(paths.Log)
			if err != nil {
				t.Logf("read override daemon log: %v", err)
			} else {
				t.Logf("override daemon log tail:\n%s", raw[max(0, len(raw)-4096):])
			}
		}
	}()

	// Run binds the health socket before starting the focus collector.
	const startupCeiling = 90 * time.Second
	select {
	case <-subscribed:
	case <-done:
		t.Fatal("override daemon exited before subscribing to focus")
	case <-time.After(startupCeiling):
		t.Fatalf("override daemon did not subscribe to focus within %v (herdr pings observed: %d, including the refused run)", startupCeiling, pings.Load())
	}

	info, err := daemon.Health(t.Context(), paths.Socket)
	require.NoError(t, err, "override daemon subscribed to focus but did not answer health")
	require.EqualValues(t, 23, info.HerdrProtocol, "the override runs protocol 23")
}

// TestDaemonRunPushesTeam: `daemon run` turns the team poll on, reading the
// tabs team's project from HERDR_PLUGIN_CONFIG_DIR, and pushes $team to the
// team's workspace in its herdr, counting its worker's tab and not its
// boss's.
func TestDaemonRunPushesTeam(t *testing.T) {
	t.Parallel()
	dir, err := os.MkdirTemp("", "dc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e := daemonEnv{herdrSock: filepath.Join(dir, "h.sock"), stateDir: filepath.Join(dir, "state")}
	srv := herdrtest.StartAt(t, e.herdrSock, func(r herdrtest.Request) herdrtest.Reply {
		switch r.Method {
		case "pane.list":
			return herdrtest.Reply{Result: map[string]any{"type": "pane_list", "panes": []map[string]any{
				{"pane_id": "wN:p1", "workspace_id": "wT", "tab_id": "wT:t1", "agent": "claude", "agent_status": "working"},
				{"pane_id": "wJ:p1", "workspace_id": "wT", "tab_id": "wT:t0", "agent": "claude", "agent_status": "working"},
			}}}
		case "workspace.list":
			return herdrtest.Reply{Result: map[string]any{"type": "workspace_list", "workspaces": []map[string]any{
				{"workspace_id": "wT", "label": "agentisan"},
			}}}
		case "tab.list":
			return herdrtest.Reply{Result: map[string]any{"type": "tab_list", "tabs": []map[string]any{
				{"tab_id": "wT:t0", "workspace_id": "wT", "label": "ag-boss"}, {"tab_id": "wT:t1", "workspace_id": "wT", "label": "ag-coder-1"},
			}}}
		case "workspace.report_metadata":
			return herdrtest.Reply{Result: map[string]any{"type": "ok"}}
		}
		return herdrtest.Reply{Result: map[string]any{"type": "pong", "version": "0.9.3", "protocol": 22}}
	})
	configDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(configDir, settings.FileName),
		[]byte("schema_version = 1\n[projects.agentisan]\nrepo = \"/nonexistent\"\nshort = \"ag\"\nlayout = \"tabs\"\n"), 0o600))
	var logs bytes.Buffer
	ctx, cancel := context.WithCancel(cli.WithLookupEnv(daemonCtx(t, e, nil, &logs),
		e.lookup(map[string]string{"HERDR_PLUGIN_CONFIG_DIR": configDir})))
	defer cancel()

	done := make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		_, err := runCtx(ctx, "daemon", "run")
		done <- err
		close(ended)
	}()
	// Its start first, then its first poll's push, each within ready
	// (QA #77, F-5).
	awaitDaemon(t, e, ended)
	var push string
	require.Eventually(t, func() bool {
		for _, r := range srv.Requests() {
			if r.Method == "workspace.report_metadata" {
				push = string(r.Params)
				return true
			}
		}
		return false
	}, ready, 10*time.Millisecond, "daemon run pushed no $team")
	assert.JSONEq(t, `{"workspace_id":"wT","source":"agentisan","tokens":{"team":"1 agent · 1 working · 0 ready"},"ttl_ms":9000}`, push)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(ready):
		t.Fatal("daemon run did not stop")
	}
	paths, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	require.NoError(t, err)
	raw, err := os.ReadFile(paths.Log)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"project":"agentisan"`, "the project came from HERDR_PLUGIN_CONFIG_DIR")
}
