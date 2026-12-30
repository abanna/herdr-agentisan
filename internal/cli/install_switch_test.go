package cli_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
)

func TestInstallOneBinary(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var calls []string
	linked := make(chan string, 1)
	release := make(chan struct{})
	e := newDaemonEnvWith(t, func(r herdrtest.Request) herdrtest.Reply {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method)
		switch r.Method {
		case "plugin.link":
			var p struct{ Path string }
			if err := json.Unmarshal(r.Params, &p); err != nil {
				t.Error(err)
			}
			linked <- p.Path
			<-release
		case "plugin.action.invoke":
			return herdrtest.Reply{Result: map[string]any{"log": map[string]string{"log_id": "ours"}}}
		case "plugin.log.list":
			return herdrtest.Reply{Result: map[string]any{"logs": []map[string]string{{"log_id": "other", "status": "failed"}, {"log_id": "ours", "status": "succeeded"}}}}
		}
		return herdrtest.Reply{Result: map[string]string{"type": "ok"}}
	})
	bin := t.TempDir()
	ctx := cli.WithLookupEnv(daemonCtx(t, e, nil, &bytes.Buffer{}), e.lookup(map[string]string{"GOBIN": bin, "PATH": bin}))
	done := make(chan error, 1)
	go func() { _, err := runCtx(ctx, "install"); done <- err }()
	var root string
	select {
	case root = <-linked:
	case err := <-done:
		t.Fatalf("before link: %v", err)
	case <-t.Context().Done():
		t.Fatal("no link")
	}
	_, err := runCtx(ctx, "install")
	close(release)
	require.ErrorContains(t, err, "install lock")
	require.ErrorContains(t, err, "retry install")
	require.ErrorContains(t, err, "backup not taken")
	require.NoError(t, <-done)
	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"plugin.link", "plugin.action.invoke", "plugin.log.list"}, calls)
	for _, file := range []string{"herdr-plugin.toml", "roles/review.md", "claude-plugin/.claude-plugin/plugin.json", "bin/herdr-agentisan"} {
		require.FileExists(t, filepath.Join(root, file))
	}
	exe, err := filepath.EvalSymlinks(filepath.Join(bin, "herdr-agentisan"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "bin/herdr-agentisan"), exe)
}

func TestInstallActionRefusesWrongDirectory(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	p := &inProcess{t: t, e: e, cancel: map[int]context.CancelFunc{}}
	ctx := cli.WithLookupEnv(daemonCtx(t, e, p, &bytes.Buffer{}), e.lookup(map[string]string{"HERDR_PLUGIN_ACTION_ID": "install"}))
	_, err := runCtx(ctx, "install")
	require.ErrorContains(t, err, "staged")
	paths, err := daemon.PathsFor(e.stateDir, e.herdrSock)
	require.NoError(t, err)
	_, err = os.Stat(paths.DB)
	require.ErrorIs(t, err, os.ErrNotExist)
}

// An exited daemon may already have committed a migration. Roll back only the
// program and only with the original layout. Neither branch may restore data.
func TestInstallExit(t *testing.T) {
	t.Parallel()
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprint("migration=", changed), func(t *testing.T) {
			var mu sync.Mutex
			var ops []string
			e := newDaemonEnvWith(t, func(r herdrtest.Request) herdrtest.Reply {
				if strings.HasPrefix(r.Method, "plugin.") {
					mu.Lock()
					ops = append(ops, r.Method)
					mu.Unlock()
				}
				switch r.Method {
				case "plugin.action.invoke":
					return herdrtest.Reply{Result: map[string]any{"log": map[string]string{"log_id": "back"}}}
				case "plugin.log.list":
					return herdrtest.Reply{Result: map[string]any{"logs": []map[string]string{{"log_id": "back", "status": "failed"}}}}
				}
				return herdrtest.Reply{Result: map[string]any{"type": "pong", "version": "0.9.3", "protocol": 22}}
			})
			proc := &inProcess{t: t, e: e, cancel: map[int]context.CancelFunc{}}
			hooks := proc.hooks()
			_, err := hooks.Spawn(t.Context())
			require.NoError(t, err)
			p, err := daemon.PathsFor(e.stateDir, e.herdrSock)
			require.NoError(t, err)
			root := filepath.Join(p.Dir, "new")
			require.NoError(t, os.MkdirAll(filepath.Join(root, "bin", "pending"), 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(e.stateDir, "install.lock"), []byte(root), 0o600))
			hooks.Spawn = func(ctx context.Context) (daemon.Spawned, error) {
				// Model process exit even though this test still owns the old PID.
				require.NoError(t, os.Remove(p.Lock))
				db, err := sql.Open("sqlite", p.DB)
				require.NoError(t, err)
				_, err = db.ExecContext(ctx, "CREATE TABLE retained(body TEXT); INSERT INTO retained VALUES ('new mail')")
				require.NoError(t, err)
				if changed {
					_, err = db.ExecContext(ctx, "PRAGMA user_version=999")
					require.NoError(t, err)
				}
				require.NoError(t, db.Close())
				dead := make(chan struct{})
				close(dead)
				return daemon.Spawned{PID: 100, Exited: dead}, nil
			}
			o := daemon.Options{StateDir: e.stateDir, HerdrSocket: e.herdrSock, Hooks: hooks, Team: &daemon.TeamOptions{Binary: filepath.Join(root, "bin", "herdr-agentisan")}}
			err = daemon.Switch(t.Context(), o)
			require.ErrorIs(t, err, daemon.ErrDaemonExited)
			mu.Lock()
			defer mu.Unlock()
			if changed {
				require.Equal(t, []string{"plugin.disable"}, ops)
				require.ErrorContains(t, err, "plugin disabled")
			} else {
				require.Equal(t, []string{"plugin.disable", "plugin.link", "plugin.action.invoke", "plugin.log.list"}, ops)
			}
			db, err := sql.Open("sqlite", p.DB)
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			var text string
			require.NoError(t, db.QueryRowContext(t.Context(), "SELECT body FROM retained").Scan(&text))
			require.Equal(t, "new mail", text)
		})
	}
}

// Losing the reply to an invoked action cannot tell us it has stopped.
func TestInstallLostLog(t *testing.T) {
	t.Parallel()
	linked := make(chan string, 2)
	started := make(chan struct{})
	release := make(chan struct{})
	e := newDaemonEnvWith(t, func(r herdrtest.Request) herdrtest.Reply {
		switch r.Method {
		case "plugin.link":
			var p struct{ Path string }
			if err := json.Unmarshal(r.Params, &p); err != nil {
				t.Error(err)
			}
			linked <- p.Path
		case "plugin.disable":
			close(started)
			<-release
			return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "failed", Message: "cannot disable"}}
		case "plugin.action.invoke":
			return herdrtest.Reply{Result: map[string]any{"log": map[string]string{"log_id": "running"}}}
		case "plugin.log.list":
			return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "log_unavailable", Message: "unreadable log"}}
		}
		return herdrtest.Reply{Result: map[string]string{"type": "ok"}}
	})
	ctx := daemonCtx(t, e, nil, &bytes.Buffer{})
	_, err := runCtx(ctx, "install")
	require.ErrorContains(t, err, "action log")
	require.Len(t, linked, 1)
	o := daemon.Options{StateDir: e.stateDir, HerdrSocket: e.herdrSock, Team: &daemon.TeamOptions{Binary: filepath.Join(<-linked, "bin", "herdr-agentisan")}}
	done := make(chan error, 1)
	go func() { done <- daemon.Switch(t.Context(), o) }()
	select {
	case <-started:
	case err = <-done:
		t.Fatalf("switch stopped before disable: %v", err)
	case <-t.Context().Done():
		t.Fatal("no switch")
	}
	_, err = runCtx(ctx, "install")
	close(release)
	require.ErrorContains(t, err, "install lock")
	require.ErrorContains(t, err, "retry install")
	require.ErrorContains(t, err, "backup not taken")
	require.ErrorContains(t, <-done, "cannot disable")
	require.Empty(t, linked)
	_, err = runCtx(ctx, "install")
	require.ErrorContains(t, err, "action log")
	require.Len(t, linked, 1)
}

// A rejected invocation never starts Switch. A retry must get all the way
// through linking, and the first build must no longer be able to take over.
func TestInstallRetryAfterRejectedInvoke(t *testing.T) {
	t.Parallel()
	linked := make(chan string, 2)
	var disables atomic.Int32
	e := newDaemonEnvWith(t, func(r herdrtest.Request) herdrtest.Reply {
		switch r.Method {
		case "plugin.link":
			var p struct{ Path string }
			if err := json.Unmarshal(r.Params, &p); err != nil {
				t.Error(err)
			}
			linked <- p.Path
		case "plugin.action.invoke":
			return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "unavailable", Message: "action unavailable"}}
		case "plugin.disable":
			disables.Add(1)
		}
		return herdrtest.Reply{Result: map[string]string{"type": "ok"}}
	})
	ctx := daemonCtx(t, e, nil, &bytes.Buffer{})
	for range 2 {
		_, err := runCtx(ctx, "install")
		require.ErrorContains(t, err, "action unavailable")
	}
	require.Len(t, linked, 2)
	first := <-linked
	require.NotEqual(t, first, <-linked)
	o := daemon.Options{StateDir: e.stateDir, HerdrSocket: e.herdrSock, Team: &daemon.TeamOptions{Binary: filepath.Join(first, "bin", "herdr-agentisan")}}
	require.ErrorContains(t, daemon.Switch(t.Context(), o), "staged")
	require.Zero(t, disables.Load())
}
