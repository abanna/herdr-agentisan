package daemon

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	agentisan "github.com/abanna/herdr-agentisan"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/store"
)

// ErrInstall indicates a failed switch. No database is ever restored.
var ErrInstall = errors.New("install failed")

// Install holds the lock through the herdr action, including any rollback.
// Only that action may start a daemon, with herdr's own directories (A51).
func Install(ctx context.Context, o Options, lookup func(string) (string, bool)) (string, error) {
	p, err := PathsFor(o.StateDir, o.HerdrSocket)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(p.Dir, 0o700); err != nil {
		return "", fmt.Errorf("install directory: %w", err)
	}
	f, err := openLock(filepath.Join(o.StateDir, "install.lock"))
	if err != nil {
		return "", err
	}
	defer f.Close() //nolint:errcheck // lock only
	if err := tryLock(f); err != nil {
		return "", fmt.Errorf("install lock: %w", err)
	}
	backup := "no prior database"
	if _, err := os.Lstat(p.DB); !errors.Is(err, os.ErrNotExist) {
		backup, err = store.Backup(ctx, p.DB)
		if err != nil {
			return "", fmt.Errorf("backup: %w", err)
		}
	}
	root, err := stage(p.Dir)
	if err != nil {
		return backup, err
	}
	if err := activate(ctx, herdr.Client{SocketPath: o.HerdrSocket}, root, "install", o.Team.Dashboard.PluginID); err != nil {
		return backup, err
	}
	return backup, publish(o.StateDir, root, lookup)
}

func stage(dir string) (string, error) {
	program, err := os.ReadFile("/proc/self/exe")
	if err != nil {
		return "", fmt.Errorf("read this program: %w", err)
	}
	root, err := os.MkdirTemp(dir, "build-")
	if err != nil {
		return "", fmt.Errorf("create plugin: %w", err)
	}
	if err := os.CopyFS(root, agentisan.Files); err != nil {
		return "", fmt.Errorf("copy plugin: %w", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "bin", "pending"), 0o700); err != nil {
		return "", fmt.Errorf("create bin: %w", err)
	}
	if err := os.WriteFile(filepath.Join(root, "bin", "herdr-agentisan"), program, 0o700); err != nil { // #nosec G306 G703 -- private executable in a fresh directory
		return "", fmt.Errorf("copy program: %w", err)
	}
	return root, nil
}

const pluginKey = "plugin_id"

type actionLog struct {
	ID             string `json:"log_id"`
	Status, Stderr string
}

func activate(ctx context.Context, c herdr.Client, root, action, id string) error {
	var job struct{ Log actionLog }
	if err := c.Call(ctx, "plugin.link", map[string]string{"path": root}, &job); err != nil {
		return fmt.Errorf("link: %w", err)
	}
	if err := c.Call(ctx, "plugin.action.invoke", map[string]string{pluginKey: id, "action_id": action}, &job); err != nil {
		return fmt.Errorf("invoke: %w", err)
	}
	for range 400 {
		var reply struct{ Logs []actionLog }
		if err := c.Call(ctx, "plugin.log.list", map[string]string{pluginKey: id}, &reply); err != nil {
			return fmt.Errorf("action log: %w", err)
		}
		for _, l := range reply.Logs {
			if l.ID == job.Log.ID && l.ID != "" && l.Status != "running" {
				if l.Status != "succeeded" {
					return fmt.Errorf("%w: %s: %s", ErrInstall, action, l.Stderr)
				}
				return nil
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return fmt.Errorf("%w: check daemon health before continuing", ErrInstall)
}

// Switch is a one-shot herdr action. Disable startup across the migration.
// A failed start may have committed migrations, even if it never served.
func Switch(ctx context.Context, o Options) error {
	p, err := PathsFor(o.StateDir, o.HerdrSocket)
	if err != nil {
		return err
	}
	root := filepath.Dir(filepath.Dir(o.Team.Binary))
	if filepath.Dir(root) != p.Dir || os.Remove(filepath.Join(root, "bin", "pending")) != nil {
		return fmt.Errorf("%w: no staged install for this server", ErrInstall)
	}
	c := herdr.Client{SocketPath: o.HerdrSocket}
	id := map[string]string{pluginKey: o.Team.Dashboard.PluginID}
	old, healthErr := Health(ctx, p.Socket)
	exe, readErr := os.Readlink(fmt.Sprintf("/proc/%d/exe", old.PID))
	if err := c.Call(ctx, "plugin.disable", id, &struct{}{}); err != nil {
		return fmt.Errorf("disable: %w", err)
	}
	if err := Stop(ctx, o); err != nil && !errors.Is(err, ErrNotRunning) {
		return err
	}
	res, err := Start(ctx, o)
	if h, e := Health(ctx, p.Socket); err == nil && res.Healthy && e == nil && h.Commit == o.Commit {
		if err := c.Call(ctx, "plugin.enable", id, &struct{}{}); err != nil {
			return fmt.Errorf("enable: %w", err)
		}
		return nil
	}
	if errors.Is(err, ErrDaemonExited) && healthErr == nil && readErr == nil {
		if v, e := store.Layout(ctx, p.DB); e == nil && v == old.StoreVersion {
			if e := activate(ctx, c, filepath.Dir(filepath.Dir(exe)), "daemon-restart", o.Team.Dashboard.PluginID); e != nil {
				return errors.Join(err, e)
			}
			if h, e := Health(ctx, p.Socket); e == nil && h.Commit == old.Commit {
				return fmt.Errorf("old version is back: %w", err)
			}
			return fmt.Errorf("%w: check the old daemon", ErrInstall)
		}
	}
	return fmt.Errorf("plugin disabled, run a verified fixed binary with install: %w", errors.Join(err, ErrInstall))
}

// publish replaces only our private link. Never overwrite a user's binary.
func publish(state, root string, lookup func(string) (string, bool)) error {
	current := filepath.Join(state, "current")
	next := filepath.Join(root, "next")
	if err := os.Symlink(filepath.Join(root, "bin", "herdr-agentisan"), next); err != nil {
		return fmt.Errorf("stage link: %w", err)
	}
	if err := os.Rename(next, current); err != nil {
		return fmt.Errorf("publish: %w", err)
	}
	bin, _ := lookup("GOBIN")
	if bin == "" {
		home, _ := lookup("HOME")
		bin = filepath.Join(home, "go", "bin")
	}
	path, _ := lookup("PATH")
	if !filepath.IsAbs(bin) || !slices.Contains(filepath.SplitList(path), bin) {
		return fmt.Errorf("%w: running, link %s on PATH", ErrInstall, current)
	}
	if err := os.MkdirAll(bin, 0o700); err != nil {
		return fmt.Errorf("create bin: %w", err)
	}
	name := filepath.Join(bin, "herdr-agentisan")
	if err := os.Symlink(current, name); err != nil {
		if got, _ := os.Readlink(name); got != current {
			return fmt.Errorf("running, link %s to %s: %w", name, current, err)
		}
	}
	return nil
}
