package workforce_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/jev"
	"github.com/abanna/herdr-agentisan/internal/preflight"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/skillinstall"
	"github.com/abanna/herdr-agentisan/internal/workforce"
	"github.com/abanna/herdr-agentisan/skills"
)

func checkRows(t *testing.T, f *fixture) []workforce.CheckRow {
	t.Helper()
	rows, err := f.svc.Check(t.Context(), "herdr-agentisan")
	require.NoError(t, err)
	require.Len(t, rows, 5)
	return rows
}

func checkFixture(t *testing.T) (*fixture, string) {
	t.Helper()
	f, home := newFixture(t, teamConfig), t.TempDir()
	f.svc.LookupEnv = func(key string) (string, bool) { return home, key == "HOME" }
	return f, home
}

func TestCheckSkillScope(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"personal only", "personal and project", "codex", "remembered codex", "home unknown"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, home := checkFixture(t)
			if name != "personal only" {
				_, err := skillinstall.Install(f.repo)
				require.NoError(t, err)
			}
			switch name {
			case "codex":
				f.h.setPane(f.boss, func(p *fakePane) { p.agent = "codex" })
			case "remembered codex":
				f.h.setPane(f.boss, func(p *fakePane) { p.agent = "" })
				f.svc.BossRoute = func(string) (string, string, string) { return "ha-boss", "typed", "codex" }
			case "home unknown":
				f.svc.LookupEnv = func(string) (string, bool) { return "", false }
			default:
				dir, err := skillinstall.Install(home)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("local"), 0o600))
			}
			row := checkRows(t, f)[4]
			assert.Equal(t, "unknown", row.State)
			assert.NotContains(t, row.Next, "skill install")
			switch {
			case strings.Contains(name, "codex"):
				assert.Contains(t, row.Detail, "not checked for Codex")
				assert.Contains(t, row.Next, ".agents/skills")
			case name == "home unknown":
				assert.Contains(t, row.Detail, "HOME")
			default:
				assert.Contains(t, row.Detail, home)
				assert.Contains(t, row.Next, "/skills")
			}
		})
	}
}

func TestCheckSkillMatchNamesItsScope(t *testing.T) {
	t.Parallel()
	f, home := checkFixture(t)
	_, err := skillinstall.Install(f.repo)
	require.NoError(t, err)
	_, err = skillinstall.Install(t.TempDir()) // A different HOME is outside the check.
	require.NoError(t, err)
	row := checkRows(t, f)[4]
	assert.Equal(t, "fine", row.State)
	assert.Contains(t, row.Detail, filepath.Join(home, ".claude", "skills", skillinstall.Name))
	assert.Contains(t, row.Detail, "other homes")

	f.h.setPane(f.boss, func(p *fakePane) { p.name, p.agent = "", "codex" })
	row = checkRows(t, f)[4]
	assert.Equal(t, "unknown", row.State)
	assert.Contains(t, row.Detail, "unseen")
	assert.Contains(t, row.Next, "boss")
	assert.NotContains(t, row.Next, "skill install")
}

func TestCheckProjectNameAdvice(t *testing.T) {
	t.Parallel()
	f, _ := checkFixture(t)
	for _, name := range []string{"New Team", "MyProject", "-team", "a.b", "é", strings.Repeat("x", settings.MaxProjectName+1)} {
		rows, err := f.svc.Check(t.Context(), name)
		require.NoError(t, err)
		assert.Equal(t, "missing", rows[0].State)
		assert.Contains(t, rows[0].Detail, name)
		assert.Contains(t, rows[0].Next, "a-z")
		assert.Contains(t, rows[0].Next, "0-9")
		assert.Contains(t, rows[0].Next, "256")
		assert.Contains(t, rows[0].Next, "workspace")
		for _, row := range rows {
			assert.NotContains(t, row.Next, "[projects.")
			assert.NotContains(t, row.Next, "--project '"+name+"'")
		}
	}
	name := "1-" + strings.Repeat("a", settings.MaxProjectName-2)
	rows, err := f.svc.Check(t.Context(), name)
	require.NoError(t, err)
	assert.Contains(t, rows[0].Next, "[projects."+settings.FormatValue(name)+"]")
	assert.Empty(t, f.h.methods())
}

func TestCheckLooksOnceWithoutAskingJevOrChangingTheTeam(t *testing.T) {
	t.Parallel()
	f, _, j := jevFixture(t, jevOn, jev.Answer{}, nil)
	checks := 0
	f.svc.Preflight = func(context.Context, string) error { checks++; return context.DeadlineExceeded }
	rows := checkRows(t, f)
	assert.Equal(t, 1, checks)
	assert.Equal(t, "unknown", rows[3].State)
	assert.NotContains(t, rows[3].Next, "team check")
	assert.Equal(t, "unknown", rows[2].State, "no running route")
	assert.Empty(t, j.all())
	assert.Equal(t, []string{"pane.list", "workspace.list", "tab.list", "agent.list"}, f.h.methods())
	assert.NoDirExists(t, filepath.Join(f.repo, ".claude", "skills"))
	workers, err := f.st.Workers(t.Context())
	require.NoError(t, err)
	assert.Empty(t, workers)
}

func TestCheckNamesUnverifiedWorkBeforeTheFirstWorker(t *testing.T) {
	t.Parallel()
	f, _ := checkFixture(t)
	f.svc.BossRoute = func(string) (string, string, string) { return "ha-boss", "typed", "claude" }
	rows := checkRows(t, f)
	assert.Equal(t, "fine", rows[0].State)
	assert.Empty(t, rows[0].Impact)
	assert.True(t, strings.HasPrefix(rows[0].Next, "Before starting workers"), "a fine row opens with no blank line: %q", rows[0].Next)
	for _, hint := range []string{
		"unchecked", "tracker", "installed coding skill can read the named issue",
		"test command", "exact wrapper with the installed coding skill", "memory", "enforces a limit",
		"turn hooks", "tell each worker", "item: <id> followed immediately by", "last line", "BOSS:", "STATUS:",
	} {
		assert.Contains(t, rows[0].Next, hint)
	}
	assert.Equal(t, "missing", rows[2].State)
	assert.Contains(t, rows[2].Next, "delivery = 'board'")
	assert.Contains(t, rows[4].Next, "skill install")
}

func TestCheckProjectNamesCodexFolderTrustStep(t *testing.T) {
	t.Parallel()
	f, _ := checkFixture(t)
	rows := checkRows(t, f)
	assert.Equal(t, "project", rows[0].Check)
	assert.Equal(t, "fine", rows[0].State)
	assert.Contains(t, rows[0].Next, "Codex asks once per folder whether to trust it. "+
		"Before the first Codex worker starts, the user runs codex --no-daemon once in a herdr pane in the project's repo and answers the prompt.")
	assert.Equal(t, []workforce.CheckRow{
		{
			Check: "boss", State: "fine", Detail: "ha-boss is on pane " + f.boss + " in workspace " + f.ws + ", tab ha-boss running claude",
			Next: "Before team up, opening the dashboard or the first boss shift, set the name once by hand even if it already matches. " + findWorkspace,
		},
		{
			Check: "delivery", State: "unknown", Detail: "No matching daemon route. Validate settings and restart after edits.",
			Impact: "Messages may be held or typed into a form", Next: "herdr plugin action invoke nerdsrun.agentisan.daemon-restart",
		},
		{Check: "tdaddy", State: "fine", Detail: "Go spawn preflight found no blocker"},
		{
			Check: "skill", State: "missing", Detail: "No project copy of herdr-workforce for Claude",
			Impact: "The boss may follow different instructions for workers and board mail", Next: "herdr-agentisan skill install --project-dir '" + f.repo + "'",
		},
	}, rows[1:])
}

const findWorkspace = "First find your team's workspace with herdr workspace list, then run herdr workspace rename <workspace> herdr-agentisan"

func TestCheckDuplicateWorkspaceLabels(t *testing.T) {
	t.Parallel()
	f, _ := checkFixture(t)
	f.h.addWorkspace("herdr-agentisan")
	row := checkRows(t, f)[1]
	assert.Equal(t, "fine", row.State)
	assert.Contains(t, row.Detail, "in workspace "+f.ws+",")
	assert.Contains(t, row.Next, "Several workspaces")
	assert.Contains(t, row.Next, "first in sidebar order")
	assert.NotContains(t, row.Next, "rename")
}

func TestCheckRemindsNothingWithoutARepo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, strings.Replace(teamConfig, "REPO", "/nonexistent-364", 1))
	assert.NotContains(t, checkRows(t, f)[0].Next, "Before starting workers")
}

func TestCheckNeverPicksAPaneToRename(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, state, hint string }{
		{"workspace", "missing", "No workspace"},
		{"workspace worker", "missing", "belongs to worker ha-coder-7"},
		{"workspace unnamed", "missing", "No workspace"},
		{"workspace unverified", "unknown", "may belong to a worker"},
		{"tab 1", "missing", "No tab"},
		{"unnamed", "missing", "herdr agent rename"},
		{"worker", "missing", "worker"},
		{"unverified", "unknown", "worker"},
		{"no agent", "missing", "agent"},
		{"failed read", "unknown", "list agents"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f, _ := checkFixture(t)
			if strings.HasPrefix(tc.name, "workspace") {
				f.h.workspaces[0].label = "elsewhere"
			}
			switch tc.name {
			case "tab 1":
				f.h.tabs[0].label = "1"
			case "unnamed", "workspace unnamed":
				f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
			case "worker", "workspace worker":
				f.bindRow(t, "ha-coder-7", "coder", f.boss)
			case "unverified", "workspace unverified":
				f.svc.MaybeWorker = func(string) bool { return true }
			case "no agent":
				f.h.setPane(f.boss, func(p *fakePane) { p.agent = "" })
			case "failed read":
				f.h.fail["agent.list"] = "oops"
			}
			rows := checkRows(t, f)
			row := rows[1]
			assert.Equal(t, tc.state, row.State)
			assert.Contains(t, row.Detail+row.Next, tc.hint)
			assert.NotContains(t, row.Next, "rename "+f.boss+" ha-boss")
			if strings.HasPrefix(tc.name, "workspace") {
				assert.Contains(t, row.Detail, "No workspace labelled herdr-agentisan")
				assert.Contains(t, row.Next, findWorkspace)
				assert.NotContains(t, row.Next, "herdr workspace rename "+f.ws)
				assert.NotContains(t, row.Next, "\n")
				assert.Equal(t, []string{"pane.list", "workspace.list", "tab.list", "agent.list"}, f.h.methods())
				if tc.name == "workspace" || tc.name == "workspace worker" {
					assert.Contains(t, row.Detail, "ha-boss is on pane "+f.boss+" in workspace "+f.ws+", tab ha-boss")
				}
				if tc.state == "missing" {
					assert.Contains(t, row.Next, "boss tab ha-boss")
					assert.Contains(t, row.Next, "herdr pane list")
					assert.Contains(t, row.Next, "herdr agent rename <verified ID> ha-boss")
				}
			}
			switch tc.name {
			case "worker", "workspace worker":
				assert.Contains(t, row.Next, "herdr agent rename "+f.boss+" ha-coder-7")
				assert.NotContains(t, row.Next, "unused name")
				assert.Contains(t, row.Detail, "ha-coder-7")
				assert.Contains(t, row.Detail, f.boss)
			case "workspace", "tab 1":
				first, rest, ok := strings.Cut(row.Next, "Only if")
				assert.True(t, ok)
				assert.Contains(t, first, f.boss)
				assert.Contains(t, first, "workspace herdr-agentisan")
				assert.Contains(t, first, "tab ha-boss")
				assert.NotContains(t, first, "rename")
				assert.Contains(t, rest, "another session")
			case "unnamed":
				assert.Contains(t, row.Detail, "No eligible pane")
				assert.Contains(t, row.Next, "herdr pane list")
			case "unverified", "workspace unverified":
				assert.NotContains(t, row.Next, "agent rename")
			}
			assert.Equal(t, "missing", rows[4].State, "independent file checks still run")
		})
	}
}

func TestCheckShowsWhereTheBossNameWent(t *testing.T) {
	t.Parallel()
	for _, elsewhere := range []bool{false, true} {
		f, _ := checkFixture(t)
		f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
		ws, tab := f.ws, "ha-coder-1"
		if elsewhere {
			ws, tab = f.h.addWorkspace("elsewhere"), "ha-boss"
		}
		holder := f.h.addTab(ws, tab, "claude", "working")
		f.h.setPane(holder, func(p *fakePane) { p.name = "ha-boss" })
		if !elsewhere {
			f.bindRow(t, "ha-coder-1", "coder", holder)
		}
		row := checkRows(t, f)[1]
		assert.Equal(t, "missing", row.State)
		for _, part := range []string{holder, ws, tab} {
			assert.Contains(t, row.Detail, part)
		}
		assert.Contains(t, row.Next, "herdr agent rename "+holder)
		assert.NotContains(t, row.Next, "rename "+holder+" ha-boss")
		if !elsewhere {
			assert.Contains(t, row.Next, "herdr agent rename "+holder+" ha-coder-1")
			assert.NotContains(t, row.Next, "unused name")
		} else {
			assert.Contains(t, row.Next, "not a worker")
		}
	}
}

func TestCheckSkillComparesEveryEmbeddedFileWithoutFollowingLinks(t *testing.T) {
	t.Parallel()
	cases := []string{"skills link", "file link", "internal link", "partial", "oversized"}
	require.NoError(t, fs.WalkDir(skills.FS, skillinstall.Name, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			cases = append(cases, strings.TrimPrefix(path, skillinstall.Name+"/"))
		}
		return err
	}))
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := checkFixture(t)
			dest := filepath.Join(f.repo, ".claude", "skills", skillinstall.Name)
			switch name {
			case "internal link":
				// Stat would follow this link inside the root and find matching bytes.
				_, err := skillinstall.Install(f.repo)
				require.NoError(t, err)
				page := filepath.Join(dest, "SKILL.md")
				require.NoError(t, os.Rename(page, page+".copy"))
				require.NoError(t, os.Symlink("SKILL.md.copy", page))
			case "skills link", "file link":
				other, err := skillinstall.Install(t.TempDir())
				require.NoError(t, err)
				if name == "skills link" {
					require.NoError(t, os.Symlink(filepath.Dir(other), filepath.Dir(dest)))
				} else {
					require.NoError(t, os.MkdirAll(dest, 0o750))
					require.NoError(t, os.Symlink(filepath.Join(other, "SKILL.md"), filepath.Join(dest, "SKILL.md")))
				}
			case "partial":
				require.NoError(t, os.MkdirAll(dest, 0o750))
			default:
				_, err := skillinstall.Install(f.repo)
				require.NoError(t, err)
				assert.Equal(t, "fine", checkRows(t, f)[4].State)
				if name == "oversized" {
					require.NoError(t, os.Truncate(filepath.Join(dest, "SKILL.md"), 1<<30))
				} else {
					path := filepath.Join(dest, name)
					raw, err := os.ReadFile(path)
					require.NoError(t, err)
					raw[0] ^= 1
					require.NoError(t, os.WriteFile(path, raw, 0o600))
				}
			}
			row := checkRows(t, f)[4]
			assert.Equal(t, "unknown", row.State)
			if strings.HasSuffix(name, " link") {
				assert.Contains(t, row.Detail, "unreadable")
				assert.Contains(t, row.Detail, "link")
				assert.NotContains(t, row.Next, "team check")
				assert.NotContains(t, row.Next, "skill install")
				return
			}
			assert.Contains(t, row.Detail, "differ")
			assert.Contains(t, row.Impact, "instructions")
			assert.NotContains(t, row.Impact, "lacks")
			assert.Contains(t, row.Next, dest)
			assert.Contains(t, row.Next, "outside .claude/skills")
			assert.Contains(t, row.Next, "herdr-agentisan skill install --project-dir '"+f.repo+"'")
			assert.Contains(t, row.Next, "local edits")
			assert.DirExists(t, dest)
		})
	}
}

func TestCheckTypedDeliveryWithUnseenBoss(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.svc.BossRoute = func(string) (string, string, string) { return "ha-boss", "typed", "" }
	row := checkRows(t, f)[2]
	assert.Equal(t, "unknown", row.State)
	assert.Contains(t, row.Detail, "unseen")
	assert.Contains(t, row.Impact, "form")
}

// The delivery row of a board team says how to try the wake-up by hand (#361).
// It judges nothing about the hook, and no other delivery gets the text.
func TestCheckBoardDeliveryPrintsTheWakeHandTest(t *testing.T) {
	t.Parallel()
	const post = "herdr-agentisan send ha-boss 'wake-up test'"
	f := newFixture(t, teamConfig)
	f.svc.BossRoute = func(string) (string, string, string) { return "ha-boss", "board", "claude" }
	row := checkRows(t, f)[2]
	assert.Equal(t, "fine", row.State)
	assert.Empty(t, row.Impact)
	assert.Contains(t, row.Next, "stop any board wait")
	assert.Contains(t, row.Next, post)
	assert.Contains(t, row.Next, "in a herdr pane of another tab")
	assert.Contains(t, row.Next, "start a turn by itself")
	assert.Contains(t, row.Next, "https://github.com/abanna/herdr-agentisan#report-item-and-stage-from-every-turn")

	for _, route := range [][2]string{{"typed", "claude"}, {"typed", "codex"}, {"held", ""}} {
		f.svc.BossRoute = func(string) (string, string, string) { return "ha-boss", route[0], route[1] }
		assert.NotContains(t, checkRows(t, f)[2].Next, post, route)
	}
}

func TestCheckReportsSettingsFailure(t *testing.T) {
	t.Parallel()
	for _, cfg := range []string{
		teamConfig + "[projects.other]\nshort='ha'\n",
		teamConfig + "[projects.other]\nrepo='REPO'\n",
		strings.Replace(teamConfig, `short = "ha"`, "", 1),
	} {
		f := newFixture(t, cfg)
		_, err := settings.Teams(f.config)
		require.Error(t, err)
		rows := checkRows(t, f)
		assert.Contains(t, rows[0].Detail, err.Error())
		assert.NotContains(t, rows[0].Next, "Before starting workers")
		for _, row := range rows {
			assert.Equal(t, "unknown", row.State)
		}
		assert.Empty(t, f.h.methods())
	}
}

func TestCheckTdaddyFailuresIndependently(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		want error
	}{
		{"tasks only", preflight.ErrTdaddyTasks},
		{"binary only", preflight.ErrTdaddyMissing},
		{"timeout", preflight.ErrTimeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			require.NoError(t, os.WriteFile(filepath.Join(f.repo, "go.mod"), []byte("module demo\n"), 0o600))
			if tc.want != preflight.ErrTdaddyTasks {
				require.NoError(t, os.WriteFile(filepath.Join(f.repo, "Taskfile.yml"), []byte("tasks:\n  tdaddy:index: {}\n  tdaddy:impact: {}\n"), 0o600))
			}
			sys := preflight.Host()
			sys.LookPath = func(string) (string, error) {
				if tc.want == preflight.ErrTdaddyMissing {
					return "", fs.ErrNotExist
				}
				return "/fake/tdaddy", nil
			}
			sys.Run = func(context.Context, string, string, ...string) error {
				if tc.want == preflight.ErrTimeout {
					return preflight.ErrTimeout
				}
				return nil
			}
			f.svc.Preflight = func(ctx context.Context, repo string) error { return preflight.Tdaddy(ctx, repo, sys) }
			row := checkRows(t, f)[3]
			assert.Equal(t, "missing", row.State)
			assert.Contains(t, row.Detail, tc.want.Error())
			assert.NotContains(t, row.Next, "team check")
			if tc.want == preflight.ErrTdaddyTasks {
				assert.Contains(t, row.Next, "tdaddy:index")
				assert.NotContains(t, row.Next, "PATH")
			} else {
				assert.NotContains(t, row.Next, "go.mod")
				assert.Contains(t, row.Next, "tdaddy --version")
				assert.NotContains(t, row.Next, "tdaddy:index")
			}
		})
	}
}

func TestCheckWithoutSettingsHasAnActionableFirstStep(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.svc.ConfigDir = ""
	rows := checkRows(t, f)
	assert.Equal(t, "missing", rows[0].State)
	assert.Contains(t, rows[0].Next, "--config-dir 'DIR'")
	assert.Contains(t, rows[0].Next, "HERDR_PLUGIN_CONFIG_DIR")
	assert.Empty(t, f.h.methods())
	f.svc.ConfigDir = f.config
	require.NoError(t, os.WriteFile(filepath.Join(f.config, "herdr-agentisan.toml"), []byte("invalid = ["), 0o600))
	for _, r := range checkRows(t, f) {
		assert.Equal(t, "unknown", r.State)
	}
	assert.Empty(t, f.h.methods())
}
