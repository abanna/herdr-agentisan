package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/preflight"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/skillinstall"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/testtmp"
)

type checkFinding struct {
	Check, State, Detail, Impact, Next string
}

// Run the public CLI against a scratch daemon. The only tdaddy in these
// repos is the one the test supplies. Never let a test inherit a live pane.
func runCheck(t *testing.T, th *teamHerdr, dir, project string) []checkFinding {
	t.Helper()
	env := map[string]string{"HERDR_SOCKET_PATH": th.path, "HERDR_PLUGIN_STATE_DIR": dir}
	cmd := cli.Root()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"team", "check", "--project", project})
	err := cmd.ExecuteContext(cli.WithLookupEnv(t.Context(), func(k string) (string, bool) { v, ok := env[k]; return v, ok }))
	require.NoError(t, err, out.String())
	t.Logf("ANSWER %s", out.String())
	var reply struct {
		OK   bool
		Data []checkFinding
	}
	require.NoError(t, json.Unmarshal(out.Bytes(), &reply))
	require.True(t, reply.OK)
	require.Len(t, reply.Data, 5)
	for i, name := range []string{"project", "boss", "delivery", "tdaddy", "skill"} {
		row := reply.Data[i]
		assert.Equal(t, name, row.Check)
		assert.NotEmpty(t, row.Detail)
		if row.State == "fine" {
			assert.Empty(t, row.Impact, row.Check)
		} else {
			assert.NotEmpty(t, row.Impact, row.Check)
			assert.NotEmpty(t, row.Next, row.Check)
		}
	}
	return reply.Data
}

func TestTeamCheckAnswers(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name, agent, mode, states string
	}{
		{"fine", "claude", "board", "fine fine fine fine fine"},
		{"new Go repo", "", "held", "unknown missing unknown missing missing"},
		{"non-Go", "codex", "typed", "fine fine fine fine unknown"},
		{"unknown project", "claude", "board", "missing unknown unknown unknown unknown"},
		{"invalid project", "claude", "board", "missing unknown unknown unknown unknown"},
		{"Claude on typed", "claude", "typed", "fine fine missing fine fine"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var th *teamHerdr
			var p *prompter
			var dir string
			repo := t.TempDir()
			write := func(name, body string) {
				t.Helper()
				path := filepath.Join(repo, name)
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
				require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
			}
			fresh := tc.name == "new Go repo"
			if fresh {
				t.Setenv("TMPDIR", testtmp.Disk())
				bin := t.TempDir()
				t.Setenv("PATH", bin)
				t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
				const list = "#!/bin/sh\necho probe >> \"$PWD/probes\"\necho '[]'\n"
				require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(list), 0o700))
				th = startTeamHerdr(t, []herdr.WorkspaceInfo{{WorkspaceID: "w1", Label: "ha"}},
					[]map[string]any{tabOf("w1:t1", "w1", "1")}, []map[string]any{paneOf("w1:p1", "w1:t1")})
				p, dir = newPrompter(th), shortDir(t)
			} else {
				th, p, dir = haTeam(t)
				write(settings.BundleMarker, "1")
				th.setPane("w14:p1", "agent", tc.agent)
			}
			if tc.name != "non-Go" {
				write("go.mod", "module example.org/demo\n")
			}
			if !fresh && tc.name != "non-Go" {
				write("Taskfile.yml", "tasks:\n  tdaddy:index: {}\n  tdaddy:impact: {}\n")
				_, err := skillinstall.Install(repo)
				require.NoError(t, err)
			}
			cfg := fmt.Sprintf("[projects.ha]\nshort='ha'\nrepo=%q\n", repo) + quietNotices
			if tc.name != "Claude on typed" {
				cfg += "[projects.ha.notices]\ndelivery='board'\n"
			}
			config := configDir(t, cfg)
			opts := teamOpts(t, dir, th, config)
			var checks, lookups atomic.Int32
			opts.Hooks.Preflight = func(ctx context.Context, path string) error {
				checks.Add(1)
				assert.Equal(t, repo, path)
				sys := preflight.Host()
				sys.LookPath = func(string) (string, error) {
					lookups.Add(1)
					if fresh {
						return "", fs.ErrNotExist
					}
					return "/fake/tdaddy", nil
				}
				sys.Run = func(_ context.Context, wd, bin string, args ...string) error {
					assert.Equal(t, repo, wd)
					assert.Equal(t, "/fake/tdaddy", bin)
					assert.Equal(t, []string{"--version"}, args)
					return nil
				}
				return preflight.Tdaddy(ctx, path, sys)
			}
			serving(t, opts, th.fakeHerdr)
			polled(t, th.srv, 2)
			assert.NoFileExists(t, filepath.Join(repo, "probes"), "a poll must not check plugins")
			health := healthy(t, dir, th.fakeHerdr).Delivery["ha"]
			require.Equal(t, tc.mode, health.Mode)
			st := stateStore(t, dir, th)
			_, err := st.Post(t.Context(), store.BoardPost{Project: "ha", Channel: store.ChannelTeam, Author: coder, Kind: "post", Body: "unread", At: time.Now()})
			require.NoError(t, err)
			before, err := st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
			require.NoError(t, err)
			project := "ha"
			switch tc.name {
			case "unknown project":
				project = "new-team"
			case "invalid project":
				project = "New Team"
			}
			rows := runCheck(t, th, dir, project)
			if fresh {
				assert.NoFileExists(t, filepath.Join(repo, "probes"), "team check must not ask a plugin")
			}
			after, err := st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			assert.Empty(t, p.all())
			for i, want := range strings.Fields(tc.states) {
				assert.Equal(t, want, rows[i].State, rows[i].Check)
			}
			if project != "ha" {
				assert.Zero(t, checks.Load())
				assert.Contains(t, rows[0].Detail, filepath.Join(config, settings.FileName))
				if project == "New Team" {
					assert.Contains(t, rows[0].Next, "workspace")
					for _, row := range rows {
						assert.NotContains(t, row.Next, project)
					}
					return
				}
				assert.Contains(t, rows[0].Next, `[projects."new-team"]`)
				assert.Contains(t, rows[0].Next, "config resolve --config-dir")
				assert.Contains(t, rows[0].Next, "--project 'new-team'")
				assert.Contains(t, rows[0].Next, "daemon-restart")
				assert.Contains(t, rows[1].Next, "project row")
				return
			}
			assert.EqualValues(t, 1, checks.Load())
			assert.Contains(t, rows[0].Next, "Before starting workers")
			assert.Contains(t, rows[0].Next, "unchecked")
			assert.Contains(t, rows[0].Detail, "short name ha")
			assert.Contains(t, rows[0].Detail, repo)
			assert.Contains(t, rows[1].Detail, "ha-boss")
			assert.Contains(t, rows[2].Detail, health.Mode)
			assert.Contains(t, rows[2].Detail, health.Provider)
			switch tc.mode {
			case "held":
				assert.Contains(t, rows[1].Detail, "No tab labelled ha-boss")
				assert.Contains(t, rows[2].Impact, "held")
			case "board":
				assert.Contains(t, rows[2].Next, "board wait")
				assert.Contains(t, rows[2].Next, "board read")
			case "typed":
				if tc.agent == "claude" {
					assert.Contains(t, rows[2].Impact, "form")
					assert.Contains(t, rows[2].Next, `[projects."ha".notices]`)
					assert.Contains(t, rows[2].Next, filepath.Join(config, settings.FileName))
					assert.Contains(t, rows[2].Next, "delivery = 'board'")
					assert.Contains(t, rows[2].Next, "daemon-restart")
				} else {
					assert.Contains(t, rows[2].Detail, "form")
				}
			}
			if fresh {
				assert.Contains(t, rows[0].Detail, settings.BundleMarker)
				assert.Contains(t, rows[3].Detail, "tdaddy:index")
				assert.Contains(t, rows[3].Detail, "tdaddy:impact")
				assert.Contains(t, rows[3].Detail, "PATH")
				assert.Contains(t, rows[3].Next, "PATH")
				assert.Contains(t, rows[3].Next, "tdaddy:index")
				assert.Contains(t, rows[3].Next, "tdaddy:impact")
				assert.Contains(t, rows[0].Next, "bundle")
				assert.Contains(t, rows[0].Next, "agentisan-skills")
				assert.Contains(t, rows[0].Next, "Cold start")
				assert.Contains(t, rows[0].Next, "daemon-restart\nBefore starting workers")
				assert.Contains(t, rows[4].Next, "skill install --project-dir")
				assert.NoDirExists(t, filepath.Join(repo, ".claude"))
			} else {
				assert.Contains(t, rows[3].Detail, "no blocker")
			}
			if tc.name == "non-Go" {
				assert.Zero(t, lookups.Load())
				assert.Contains(t, rows[4].Detail, "not checked for Codex")
			} else {
				assert.EqualValues(t, 1, lookups.Load())
			}
		})
	}
}

func TestCheckUsesRunningDeliveryAfterConfigEdit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	th, _, dir := haTeam(t)
	cfg := workforceConfig(t)
	serving(t, teamOpts(t, dir, th, cfg), th.fakeHerdr)
	polled(t, th.srv, 2)
	file := filepath.Join(cfg, settings.FileName)
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, append(raw, "[projects.ha.notices]\ndelivery='board'\n"...), 0o600))
	row := runCheck(t, th, dir, "ha")[2]
	assert.Contains(t, row.Detail, "typed")
	assert.Contains(t, row.Next, "restart")
	require.NoError(t, os.WriteFile(file, bytes.Replace(raw, []byte(`short = "ha"`), []byte(`short = "new"`), 1), 0o600))
	row = runCheck(t, th, dir, "ha")[2]
	assert.Equal(t, "unknown", row.State)
	assert.Contains(t, row.Next, "restart")
}
