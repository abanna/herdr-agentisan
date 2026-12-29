package settings_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/settings"
)

const pluginProject = "schema_version = 1\n[projects.app]\nrepo = \"REPO\"\nshort = \"ap\"\n"

// pluginCLI confines discovery to a disposable home and a single executable.
// A real installation or the contents of installPath must never be consulted.
func pluginCLI(t *testing.T, repo string) string {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("PATH", bin)
	t.Setenv("EXPECT_HOME", home)
	t.Setenv("EXPECT_DIR", repo)
	t.Setenv("REPLY", "[]")
	t.Setenv("BEHAVIOR", "")
	const script = `#!/bin/sh
echo "$*" >> "$EXPECT_HOME/calls"
[ "$PWD" = "$EXPECT_DIR" ] && [ "$HOME" = "$EXPECT_HOME" ] && [ "$CLAUDE_CONFIG_DIR" = "$HOME/claude" ] || exit 8
[ "$#" = 3 ] && [ "$*" = "plugin list --json" ] || exit 9
case "$BEHAVIOR" in
  fail) echo private-diagnostic >&2; exit 1 ;;
  hang) exec /bin/sleep 30 ;;
esac
printf '%s\n' "$REPLY"
`
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o700))
	return filepath.Join(home, "calls")
}

// loadAsking loads app and asks for its plugin, as config resolve, worker
// spawn and team up do; a load alone starts no provider.
func loadAsking(t *testing.T, dir string) (settings.Resolved, error) {
	t.Helper()
	res, err := settings.Load(settings.LoadOptions{ConfigDir: dir, Project: "app"})
	require.NoError(t, err)
	return res, res.Profile.AskPlugin()
}

func TestLoadPluginInstallations(t *testing.T) {
	const id = "agentisan-skills@nerds-run"
	const row = `{"id":%q,"scope":%q,"projectPath":%q,"enabled":true,"projectEnabled":false,"installPath":"/nonexistent"}`
	for _, tc := range []struct {
		name, id, scope, project, want string
	}{
		{"user", id, "user", "", ""},
		{"local", id, "local", "here", ""},
		{"project", id, "project", "here", ""},
		{"another clone", id, "local", "other", "not installed"},
		{"another project", id, "project", "other", "not installed"},
		{"user with a project", id, "user", "here", "not installed"},
		{"missing project", id, "project", "", "not installed"},
		{"wrong marketplace", "agentisan-skills@elsewhere", "user", "", "not installed"},
		{"unknown scope", id, "unknown", "here", "not installed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, repo, other := t.TempDir(), filepath.Join(t.TempDir(), "checkout one"), t.TempDir()
			require.NoError(t, os.Mkdir(repo, 0o700))
			writeFile(t, dir, settings.FileName, pluginProject, repo)
			calls := pluginCLI(t, repo)
			path := map[string]string{"here": repo, "other": other}[tc.project]
			t.Setenv("REPLY", "["+fmt.Sprintf(row, id, "project", other)+","+fmt.Sprintf(row, tc.id, tc.scope, path)+"]")
			got, err := loadAsking(t, dir)
			if tc.want != "" {
				require.ErrorIs(t, err, settings.ErrBypassesAgentisan)
				assert.ErrorContains(t, err, tc.want)
				assert.ErrorContains(t, err, settings.BundleMarker)
			} else {
				require.NoError(t, err)
				assert.Equal(t, repo, got.Profile.Repo)
			}
			raw, err := os.ReadFile(calls)
			require.NoError(t, err)
			assert.Equal(t, "plugin list --json\n", string(raw))
		})
	}
}

func TestLoadPluginLinkedWorktree(t *testing.T) {
	for _, tc := range []struct {
		name, back string
		allowed    bool
	}{
		{"reciprocal", "here", true},
		{"one-way", "", false},
		{"wrong checkout", "other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, repo, main := t.TempDir(), t.TempDir(), t.TempDir()
			writeFile(t, dir, settings.FileName, pluginProject, repo)
			pluginCLI(t, repo)
			slot := filepath.Join(main, ".git", "worktrees", "linked one")
			require.NoError(t, os.MkdirAll(slot, 0o700))
			writeFile(t, repo, ".git", "gitdir: "+slot+"\n", repo)
			if tc.back != "" {
				back := map[string]string{"here": repo, "other": t.TempDir()}[tc.back]
				writeFile(t, slot, "gitdir", filepath.Join(back, ".git")+"\n", repo)
			}
			t.Setenv("REPLY", fmt.Sprintf(`[{"id":"agentisan-skills@nerds-run","scope":"local","projectPath":%q,"enabled":true}]`, main))
			_, err := loadAsking(t, dir)
			if tc.allowed {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, settings.ErrBypassesAgentisan)
				assert.ErrorContains(t, err, "not installed")
			}
		})
	}
}

func TestLoadPluginRefusals(t *testing.T) {
	const first = `[{"id":"agentisan-skills@nerds-run","scope":"user"`
	for _, tc := range []struct {
		name, reply, behavior, want string
	}{
		{"absent", "[]", "", "not installed"},
		{"disabled", first + `,"enabled":false}]`, "", "not enabled"},
		{"unknown", first + `}]`, "", "not enabled"},
		{"errors", first + `,"enabled":true,"errors":["private-diagnostic"]}]`, "", "load errors"},
		{"details", first + `,"enabled":true,"errorDetails":[{"type":"private-diagnostic"}]}]`, "", "load errors"},
		{"broken JSON", `[{}`, "", "invalid JSON"},
		{"wrong shape", `{"installed":[]}`, "", "invalid JSON"},
		{"wrong type", first + `,"enabled":"true"}]`, "", "invalid JSON"},
		{"failure", "[]", "fail", "failed"},
		{"timeout", "[]", "hang", "timed out"},
		{"no CLI", "[]", "missing", "failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, repo := t.TempDir(), t.TempDir()
			writeFile(t, dir, settings.FileName, pluginProject, repo)
			pluginCLI(t, repo)
			t.Setenv("REPLY", tc.reply)
			t.Setenv("BEHAVIOR", tc.behavior)
			if tc.behavior == "missing" {
				t.Setenv("PATH", t.TempDir())
			}
			start := time.Now()
			_, err := loadAsking(t, dir)
			require.ErrorIs(t, err, settings.ErrBypassesAgentisan)
			assert.ErrorContains(t, err, tc.want)
			assert.ErrorContains(t, err, settings.BundleMarker)
			assert.ErrorContains(t, err, "claude")
			assert.NotContains(t, err.Error(), "private-diagnostic")
			assert.Less(t, time.Since(start), 10*time.Second)
		})
	}
}

func TestNoPluginProbeForBundlesOrSharedSettings(t *testing.T) {
	dir, repo := t.TempDir(), t.TempDir()
	calls := pluginCLI(t, repo)
	writeFile(t, dir, settings.FileName, pluginProject, repo)
	_, err := settings.Load(settings.LoadOptions{ConfigDir: dir})
	require.NoError(t, err)
	_, err = settings.Teams(dir)
	require.NoError(t, err)
	_, err = settings.Rotations(settings.LoadOptions{ConfigDir: dir})
	require.NoError(t, err)
	_, err = settings.Headers(dir)
	require.NoError(t, err)
	_, err = settings.ReadTestLocks(dir)
	require.NoError(t, err)
	_, err = settings.Notices(dir)
	require.NoError(t, err)
	_, err = settings.Load(settings.LoadOptions{ConfigDir: dir, Project: "app"})
	require.NoError(t, err, "a load alone asks nothing")
	for _, dirMarker := range []bool{false, true} {
		target := newRepo(t)
		if dirMarker {
			target = repo
			require.NoError(t, os.MkdirAll(filepath.Join(target, settings.BundleMarker), 0o700))
		}
		writeFile(t, dir, settings.FileName, pluginProject, target)
		got, err := settings.Load(settings.LoadOptions{ConfigDir: dir, Project: "app"})
		if dirMarker {
			require.ErrorIs(t, err, settings.ErrBypassesAgentisan)
			assert.ErrorContains(t, err, "not a regular file")
		} else {
			require.NoError(t, err)
			assert.Equal(t, target, got.Profile.Repo)
		}
	}
	assert.NoFileExists(t, calls)
}
