package workforce_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/testtmp"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

const (
	pluginFlag = "plugins.agentisan@personal.enabled=true"
	codexOn    = `{"installed":[{"pluginId":"agentisan@personal","installed":true,"enabled":true}]}`
	claudeOn   = `[{"id":"agentisan-skills@nerds-run","scope":"user","enabled":true}]`
	claudeOff  = `[{"id":"agentisan-skills@nerds-run","scope":"user","enabled":false}]`
)

func pluginFixture(t *testing.T, config string, bundle bool) (*fixture, string) {
	t.Helper()
	f := newFixture(t, config)
	return f, pluginize(t, f, bundle)
}

// pluginize puts stand-in providers on f's PATH, and without bundle takes the
// repo's marker away; it returns the stand-ins' directory.
func pluginize(t *testing.T, f *fixture, bundle bool) string {
	t.Helper()
	if !bundle {
		marker := filepath.Join(f.repo, settings.BundleMarker)
		require.NoError(t, os.Rename(marker, marker+".unused"))
	}
	t.Setenv("TMPDIR", testtmp.Disk())
	bin, home := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	t.Setenv("EXPECT_HOME", home)
	t.Setenv("EXPECT_REPO", f.repo)
	t.Setenv("CLAUDE_LIST", claudeOn)
	t.Setenv("CODEX_LIST", codexOn)
	t.Setenv("CLAUDE_PROJECT_LIST", claudeOn)
	const check = `#!/bin/sh
echo "$*" >> "$0.calls"
[ "$PWD" = "$EXPECT_REPO" ] && [ "$HOME" = "$EXPECT_HOME" ] || exit 7
`
	const claude = `[ "$CLAUDE_CONFIG_DIR" = "$HOME/claude" ] || exit 8
# As claude 2.1.358: an option after "plugin list --json" is unknown, and
# --setting-sources=project reports a plugin on for the user only as off.
list="$CLAUDE_LIST"
while :; do
  case "$1" in
    --setting-sources=project) list="$CLAUDE_PROJECT_LIST"; shift ;;
    --settings=*) shift ;;
    *) break ;;
  esac
done
[ "$*" = "plugin list --json" ] || exit 1
printf '%s\n' "$list"
`
	const codex = `[ "$CODEX_HOME" = "$HOME/codex" ] && [ "$#" = 5 ] && [ "$*" = "-c plugins.agentisan@personal.enabled=true plugin list --json" ] || exit 9
case "$CODEX_LIST" in
  fail) echo private-diagnostic >&2; exit 1 ;;
  hang) exec /bin/sleep 30 ;;
esac
printf '%s\n' "$CODEX_LIST"
`
	for name, body := range map[string]string{"claude": claude, "codex": codex} {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(check+body), 0o700))
	}
	return bin
}

// A group's Codex command outranks review's built-in one. The project
// command alone only reaches the coder.
func pluginConfig(t *testing.T, group string, command []string) string {
	t.Helper()
	raw, err := json.Marshal(command)
	require.NoError(t, err)
	key, config := "projects.herdr-agentisan", teamConfig
	if group != "coder" {
		key += ".groups." + group
	}
	if !strings.Contains(teamConfig, "groups."+group+"]") {
		config += fmt.Sprintf("\n[%s]\nworkers = 0\nslots = 1\n", key)
	}
	return config + fmt.Sprintf("\n[%s.agent.codex]\ncommand = %s\n", key, raw)
}

func TestSpawnPluginCodexCommands(t *testing.T) {
	shared := []string{"codex", "--no-daemon", "--sandbox", "danger-full-access", "-c", pluginFlag}
	for _, tc := range []struct {
		name, group     string
		command, launch []string
	}{
		{"bare", "coder", []string{"codex", "-c", pluginFlag}, []string{"-c", pluginFlag, "--no-daemon", "--sandbox", "danger-full-access"}},
		{"shared", "coder", []string{"codex", "--no-daemon", "-c", pluginFlag}, []string{"--no-daemon", "-c", pluginFlag, "--sandbox", "danger-full-access"}},
		{"coder sandbox", "coder", []string{"codex", "--no-daemon", "--sandbox", "danger-full-access", "-c", pluginFlag}, []string{"--no-daemon", "--sandbox", "danger-full-access", "-c", pluginFlag}},
		{"review", "review", []string{"codex", "--no-daemon", "--sandbox", "read-only", "-c", pluginFlag}, []string{"--no-daemon", "--sandbox", "read-only", "-c", pluginFlag}},
		{"sandbox, daemon left out", "coder", []string{"codex", "--sandbox", "danger-full-access", "-c", pluginFlag}, []string{"--sandbox", "danger-full-access", "-c", pluginFlag, "--no-daemon"}},
		{"option first", "coder", []string{"codex", "-c", pluginFlag, "--no-daemon"}, []string{"-c", pluginFlag, "--no-daemon", "--sandbox", "danger-full-access"}},
		{"checker", "checker", shared, shared[1:]},
		{"librarian", "librarian", shared, shared[1:]},
		{"historian, read only", "historian", []string{"codex", "--sandbox", "read-only", "--no-daemon", "-c", pluginFlag}, []string{"--sandbox", "read-only", "--no-daemon", "-c", pluginFlag}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, bin := pluginFixture(t, pluginConfig(t, tc.group, tc.command), false)
			res, err := settings.Load(settings.LoadOptions{ConfigDir: f.config, Project: "herdr-agentisan"})
			require.NoError(t, err)
			agent, err := res.Profile.AgentFor(tc.group, "codex")
			require.NoError(t, err)
			require.Equal(t, tc.command, agent.Command)
			t.Logf("AgentFor(%q, codex) = %q", tc.group, agent.Command)
			_, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: tc.group, Provider: "codex", Count: 1})
			require.NoError(t, err)
			starts := f.h.params("agent.start")
			require.Len(t, starts, 1)
			assert.Equal(t, "codex", starts[0]["kind"])
			assert.Equal(t, append(tc.launch, "-c", "check_for_update_on_startup=false"), asStrings(t, starts[0]["args"]))
			assert.FileExists(t, filepath.Join(bin, "codex.calls"))
		})
	}
}

func asStrings(t *testing.T, args any) []string {
	t.Helper()
	var out []string
	for _, arg := range args.([]any) {
		out = append(out, arg.(string))
	}
	return out
}

func TestPluginRefusedBeforeOpening(t *testing.T) {
	const good = `["codex","--no-daemon","--sandbox","read-only","-c","plugins.agentisan@personal.enabled=true"]`
	for _, tc := range []struct {
		name, command, reply, want string
	}{
		{"Claude missing", good, codexOn, "claude"},
		{"Codex missing", good, `{"installed":[],"available":[{"pluginId":"agentisan@personal","enabled":true}]}`, "not installed"},
		{"wrong plugin", good, strings.Replace(codexOn, "@personal", "@other", 1), "not installed"},
		{"not installed", good, strings.Replace(codexOn, "true", "false", 1), "not installed"},
		{"disabled", good, strings.Replace(codexOn, `"enabled":true`, `"enabled":false`, 1), "not enabled"},
		{"load errors", good, strings.Replace(codexOn, `"enabled":true`, `"enabled":true,"errors":["private-diagnostic"]`, 1), "load errors"},
		{"bad JSON", good, "{", "invalid JSON"},
		{"failed", good, "fail", "failed"},
		{"hang", good, "hang", "timed out"},
		{"no option", `["codex","--no-daemon"]`, codexOn, "-c"},
		{"other override", strings.Replace(good, `"-c"`, `"-c","x=1","-c"`, 1), codexOn, "-c"},
		{"extra argv", strings.Replace(good, `"-c"`, `"--search","-c"`, 1), codexOn, "-c"},
		{"duplicate", strings.Replace(good, `"-c"`, `"-c","plugins.agentisan@personal.enabled=true","-c"`, 1), codexOn, "-c"},
		{"unsafe review", strings.Replace(good, "read-only", "danger-full-access", 1), codexOn, "-c"},
		{"one argument", strings.Replace(good, `"-c","plugins`, `"-c plugins`, 1), codexOn, "-c"},
		{"daemon twice", strings.Replace(good, `"-c"`, `"--no-daemon","-c"`, 1), codexOn, "-c"},
		{"sandbox twice", strings.Replace(good, `"-c"`, `"--sandbox","read-only","-c"`, 1), codexOn, "-c"},
		{"sandbox joined", strings.Replace(good, `"--sandbox","read-only"`, `"--sandbox=read-only"`, 1), codexOn, "-c"},
		{"sandbox alone", `["codex","-c","plugins.agentisan@personal.enabled=true","--sandbox"]`, codexOn, "-c"},
		{"option alone", `["codex","--no-daemon","-c"]`, codexOn, "-c"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := strings.Replace(teamConfig, "workers = 0", "workers = 1", 1) + "\n[projects.herdr-agentisan.groups.review.agent.codex]\ncommand = " + tc.command + "\n"
			f, bin := pluginFixture(t, config, false)
			t.Setenv("CODEX_LIST", tc.reply)
			if tc.name == "Claude missing" {
				t.Setenv("CLAUDE_LIST", "[]")
			}
			_, spawnErr := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "review", Count: 1})
			_, upErr := f.svc.Up(t.Context(), workforce.UpRequest{})
			for _, err := range []error{spawnErr, upErr} {
				require.ErrorIs(t, err, settings.ErrBypassesAgentisan)
				assert.ErrorContains(t, err, tc.want)
				assert.NotContains(t, err.Error(), "private-diagnostic")
			}
			for _, method := range []string{"workspace.create", "tab.create", "pane.split", "agent.start"} {
				assert.Empty(t, f.h.params(method), method)
			}
			if tc.command != good || tc.name == "Claude missing" {
				assert.NoFileExists(t, filepath.Join(bin, "codex.calls"))
			}
		})
	}
}

func TestPluginClaudeOverrides(t *testing.T) {
	f, bin := pluginFixture(t, teamConfig+`
[projects.herdr-agentisan.groups.coder.agent.claude]
command = ["claude","--verbose","--setting-sources","project","--settings=local opts.json"]
`, false)
	t.Setenv("CLAUDE_PROJECT_LIST", claudeOff)
	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, settings.ErrBypassesAgentisan)
	assert.ErrorContains(t, err, "not enabled")
	assert.Empty(t, f.h.params("tab.create"))
	t.Setenv("CLAUDE_PROJECT_LIST", claudeOn)
	_, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	calls, err := os.ReadFile(filepath.Join(bin, "claude.calls"))
	require.NoError(t, err)
	assert.Contains(t, string(calls), "--setting-sources=project --settings=local opts.json plugin list --json\n")
	assert.NotContains(t, string(calls), "--verbose")
}

// The debugger loads the project's settings only, so the plugin must be on
// there: on for the user alone, it is off in its session.
func TestPluginDebugger(t *testing.T) {
	for _, tc := range []struct{ name, project string }{{"project", claudeOn}, {"user only", claudeOff}} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newDebuggerFixture(t, "")
			pluginize(t, f, false)
			t.Setenv("CLAUDE_PROJECT_LIST", tc.project)
			_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: settings.DebuggerType, Count: 1})
			if tc.project == claudeOn {
				require.NoError(t, err)
				assert.Len(t, f.h.params("agent.start"), 1)
				return
			}
			require.ErrorIs(t, err, settings.ErrBypassesAgentisan)
			assert.ErrorContains(t, err, "not enabled")
			assert.ErrorContains(t, err, "project's settings")
			assert.Empty(t, f.h.params("tab.create"))
		})
	}
}

// Only config resolve, worker spawn and team up ask a provider: team status,
// and the dashboard that reads it, never start one or fail for its answer.
func TestPluginStatusAsksNothing(t *testing.T) {
	f, bin := pluginFixture(t, teamConfig, false)
	t.Setenv("CLAUDE_LIST", "[]")
	_, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.NoFileExists(t, filepath.Join(bin, "claude.calls"))
	assert.NoFileExists(t, filepath.Join(bin, "codex.calls"))
}

// team up with nothing to open still refuses a project that has neither.
func TestPluginUpRefusesWithNothingToSpawn(t *testing.T) {
	config := strings.NewReplacer("workers = 2", "workers = 0", "workers = 1", "workers = 0").Replace(teamConfig)
	f, _ := pluginFixture(t, config, false)
	t.Setenv("CLAUDE_LIST", "[]")
	_, err := f.svc.Up(t.Context(), workforce.UpRequest{})
	require.ErrorIs(t, err, settings.ErrBypassesAgentisan)
	assert.ErrorContains(t, err, "not installed")
}

func TestPluginTeamUpAndBundleBypass(t *testing.T) {
	for _, bundle := range []bool{false, true} {
		t.Run(fmt.Sprint("bundle=", bundle), func(t *testing.T) {
			config := strings.Replace(teamConfig, "workers = 0", "workers = 1", 1)
			if !bundle {
				config += `
[projects.herdr-agentisan.groups.review.agent.codex]
command = ["codex","--no-daemon","--sandbox","read-only","-c","plugins.agentisan@personal.enabled=true"]
`
			}
			f, bin := pluginFixture(t, config, bundle)
			_, err := f.svc.Up(t.Context(), workforce.UpRequest{})
			require.NoError(t, err)
			starts := f.h.params("agent.start")
			require.Len(t, starts, 4)
			for _, s := range starts {
				args := asStrings(t, s["args"])
				if s["kind"] == "codex" && !bundle {
					assert.Equal(t, []string{"--no-daemon", "--sandbox", "read-only", "-c", pluginFlag, "-c", "check_for_update_on_startup=false"}, args)
				} else {
					assert.NotContains(t, args, pluginFlag)
				}
			}
			for _, name := range []string{"claude.calls", "codex.calls"} {
				if bundle {
					assert.NoFileExists(t, filepath.Join(bin, name))
				} else {
					assert.FileExists(t, filepath.Join(bin, name))
				}
			}
		})
	}
}
