package workforce_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/debugger"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// withHooks is a Claude worker's launch: args, then the turn hooks (A42).
func withHooks(args ...string) []string { return append(args, "--settings", workforce.TurnHooks) }

// withHooksAny is withHooks as agent.start's params decode.
func withHooksAny(args ...any) []any { return append(args, "--settings", workforce.TurnHooks) }

// TestTurnHooksAreTheSamples: the --settings a Claude worker starts with is
// the sample's two `report turn` hooks, value for value, so Claude Code runs a
// handler the user installed from the sample only once (A42). The sample's
// wake hooks are a boss's: no worker is started with one (A90).
func TestTurnHooksAreTheSamples(t *testing.T) {
	t.Parallel()
	sample, err := os.ReadFile(filepath.Join("..", "..", "docs", "config", "claude-hooks.example.json"))
	require.NoError(t, err)
	type group struct {
		Hooks []map[string]any `json:"hooks"`
	}
	var want, got struct {
		Hooks map[string][]group `json:"hooks"`
	}
	require.NoError(t, json.Unmarshal(sample, &want))
	require.NoError(t, json.Unmarshal([]byte(workforce.TurnHooks), &got))
	require.Len(t, want.Hooks["Stop"], 1)
	require.Len(t, want.Hooks["Stop"][0].Hooks, 2)
	want.Hooks["Stop"][0].Hooks = want.Hooks["Stop"][0].Hooks[:1]
	delete(want.Hooks, "SessionStart")
	assert.Equal(t, want, got)
}

// TestTurnHooksAreShellSafe: herdr types the --settings value into the
// pane's shell inside single quotes (A46), where a quote ends them and fish
// reads a backslash as an escape; anything unprintable is never typed.
func TestTurnHooksAreShellSafe(t *testing.T) {
	t.Parallel()
	for i := range len(workforce.TurnHooks) {
		c := workforce.TurnHooks[i]
		assert.True(t, c >= 0x20 && c < 0x7f, "byte %d is printable ASCII", i)
	}
	assert.NotContains(t, workforce.TurnHooks, "'")
	assert.NotContains(t, workforce.TurnHooks, `\`)
}

// TestPlanPassesTheTurnHooks: a Claude launch ends with the turn hooks, and
// one whose command passes a --settings of its own, in either form, never
// gets a second (the plugin's hooks are added after, #239), since Claude Code applies only one --settings; a Codex
// launch never gets them.
func TestPlanPassesTheTurnHooks(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		command []string
		want    []string
	}{
		"claude":                    {command: []string{"claude"}, want: withHooks("--name", "ha-coder-1")},
		"claude with its own flags": {command: []string{"claude", "--permission-mode", "auto"}, want: withHooks("--permission-mode", "auto", "--name", "ha-coder-1")},
		"its own --settings":        {command: []string{"claude", "--settings", "/etc/mine.json"}, want: []string{"--settings", "/etc/mine.json", "--name", "ha-coder-1"}},
		"its own --settings=":       {command: []string{"claude", `--settings={"model":"opus"}`}, want: []string{`--settings={"model":"opus"}`, "--name", "ha-coder-1"}},
		// Matched whole, as Claude matches a long flag (A53).
		"a longer flag is not it": {command: []string{"claude", "--settings-file", "x"}, want: withHooks("--settings-file", "x", "--name", "ha-coder-1")},
		"nor one in another case": {command: []string{"claude", "--SETTINGS", "x"}, want: withHooks("--SETTINGS", "x", "--name", "ha-coder-1")},
		// A Codex coder gets its type's sandbox instead (A59).
		"codex": {command: []string{"codex"}, want: []string{"--no-daemon", "--sandbox", "danger-full-access", "-c", "check_for_update_on_startup=false"}},
		"codex passing --settings": {
			command: []string{"codex", "--settings", "x"}, want: []string{"--settings", "x", "--no-daemon", "--sandbox", "danger-full-access", "-c", "check_for_update_on_startup=false"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &settings.Profile{Agent: settings.Agent{Command: tc.command}}
			_, args, err := workforce.Plan(p, "coder", "", "")
			require.NoError(t, err)
			assert.Equal(t, tc.want, args)
			n := 0
			for _, a := range args {
				if a == "--settings" || strings.HasPrefix(a, "--settings=") {
					n++
				}
			}
			assert.LessOrEqual(t, n, 1, "never two --settings")
		})
	}
}

// ownSettings is teamConfig with the coder group's agent passing its own
// --settings file, which A53 lets a command do.
var ownSettings = strings.Replace(teamConfig, "[projects.herdr-agentisan.groups.coder]\n", "[projects.herdr-agentisan.groups.coder]\nagent = { command = [\"claude\", \"--settings\", \"/etc/mine.json\"] }\n", 1)

// checkout is the plugin's own checkout, this one, as the daemon is given it.
func checkout(t *testing.T) debugger.Launch {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	return debugger.Launch{Root: root, Bin: filepath.Join(root, "bin", "herdr-agentisan"), ServerDir: t.TempDir()}
}

// TestClaudePluginHooksAreTheSample: the plugin a worker with its own
// --settings loads has a manifest that names it, and exactly the sample's
// hooks, value for value (#239); its wake hooks are silent in a worker (A90).
func TestClaudePluginHooksAreTheSample(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(checkout(t).Root, "claude-plugin")
	read := func(path string) (v map[string]any) {
		body, err := os.ReadFile(path) //nolint:gosec // this repository's own files
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(body, &v))
		return v
	}
	assert.NotEmpty(t, read(filepath.Join(dir, ".claude-plugin", "plugin.json"))["name"])
	assert.Equal(t, read(filepath.Join("..", "..", "docs", "config", "claude-hooks.example.json")), read(filepath.Join(dir, "hooks", "hooks.json")))
}

// TestSpawnAddsTheTurnHooksPluginBesideOwnSettings: a Claude worker whose
// command passes its own --settings keeps it as it is and gets the turn hooks
// from the plugin's --plugin-dir, with no warning; a group whose command has
// none gets them as --settings, and no plugin (#239).
func TestSpawnAddsTheTurnHooksPluginBesideOwnSettings(t *testing.T) {
	t.Parallel()
	f := newFixture(t, ownSettings)
	f.svc.Debugger = checkout(t)
	dir := filepath.Join(f.svc.Debugger.Root, "claude-plugin")

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
	require.NoError(t, err)
	require.Len(t, res.Workers, 2)
	assert.Empty(t, res.Warnings)
	for _, id := range []string{"ha-coder-1", "ha-coder-2"} {
		assert.Equal(t, []any{"--settings", "/etc/mine.json", "--name", id, "--plugin-dir", dir}, startArgs(f)[id])
	}

	_, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "qa", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, withHooksAny("--name", "ha-qa-1"), startArgs(f)["ha-qa-1"])
}

// TestOwnSettingsWithoutThePluginFilesOnlyWarns: where the daemon's plugin
// checkout is not an absolute path, or lacks one of the plugin's two files, a
// Claude worker whose command has its own --settings still starts, without
// --plugin-dir. Spawn and team up warn once for its group, naming what is
// missing and what its workers will not report (#239).
func TestOwnSettingsWithoutThePluginFilesOnlyWarns(t *testing.T) {
	t.Parallel()
	const manifest, hooks = "claude-plugin/.claude-plugin/plugin.json", "claude-plugin/hooks/hooks.json"
	for name, tc := range map[string]struct {
		files []string
		root  string // instead of a checkout holding files
		want  string
	}{
		"no manifest":         {files: []string{hooks}, want: manifest},
		"no hooks":            {files: []string{manifest}, want: hooks},
		"a relative checkout": {root: filepath.Join("..", ".."), want: "not an absolute path"},
	} {
		for op, open := range map[string]func(*fixture) ([]string, error){
			"spawn": func(f *fixture) ([]string, error) {
				res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
				return res.Warnings, err
			},
			"team up": func(f *fixture) ([]string, error) {
				res, err := f.svc.Up(t.Context(), workforce.UpRequest{})
				return res.Warnings, err
			},
		} {
			t.Run(name+"/"+op, func(t *testing.T) {
				t.Parallel()
				f := upFixture(t, ownSettings)
				f.svc.Debugger.Root = tc.root
				if tc.root == "" {
					f.svc.Debugger.Root = t.TempDir()
				}
				for _, file := range tc.files {
					path := filepath.Join(f.svc.Debugger.Root, file)
					require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
					require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))
				}

				warnings, err := open(f)
				require.NoError(t, err)
				for _, id := range []string{"ha-coder-1", "ha-coder-2"} {
					assert.Equal(t, []any{"--settings", "/etc/mine.json", "--name", id}, startArgs(f)[id])
				}
				require.Len(t, warnings, 1, "one warning for the group, not one per worker")
				for _, want := range []string{"coder's agent command passes a --settings of its own", tc.want, "its workers will not report their item and stage"} {
					assert.Contains(t, warnings[0], want)
				}
				assert.NotContains(t, warnings[0], "/etc/mine.json", "the value, which may hold anything, is never echoed")
			})
		}
	}
}

// startArgs is each agent.start's arguments by the agent's name: workers
// come up side by side, in no set order.
func startArgs(f *fixture) map[string]any {
	out := map[string]any{}
	for _, s := range f.h.params("agent.start") {
		name, _ := s["name"].(string)
		out[name] = s["args"]
	}
	return out
}

// TestUpAddsTheTurnHooksPluginBesideOwnSettings: with a --settings in the
// shared [agent] command, team up gives every Claude group the plugin; the
// debugger, whose fence carries the hooks, and a Codex worker get none (#239).
func TestUpAddsTheTurnHooksPluginBesideOwnSettings(t *testing.T) {
	t.Parallel()
	config := debuggerTeam("[debugger]\nenv_file = \""+filepath.Join(t.TempDir(), "elastic.env")+"\"\n", "")
	for _, r := range [][2]string{
		{`"--permission-mode", "acceptEdits"`, `"--settings", "/etc/mine.json"`},
		{"groups.debugger]\nworkers = 0", "groups.debugger]\nworkers = 1"},
		{"groups.review]\nworkers = 0", "groups.review]\nagent = { command = [\"codex\"] }\nworkers = 1"},
	} {
		require.Contains(t, config, r[0])
		config = strings.Replace(config, r[0], r[1], 1)
	}
	f := upFixture(t, config)
	f.svc.Debugger = checkout(t)
	dir := filepath.Join(f.svc.Debugger.Root, "claude-plugin")

	res, err := f.svc.Up(t.Context(), workforce.UpRequest{})
	require.NoError(t, err)
	assert.Empty(t, res.Warnings)
	args := startArgs(f)
	require.Len(t, args, 5, "two coders, a QA, the reviewer and the debugger")
	for _, id := range []string{"ha-coder-1", "ha-coder-2", "ha-qa-1"} {
		assert.Equal(t, []any{"--settings", "/etc/mine.json", "--model", "opus", "--name", id, "--plugin-dir", dir}, args[id])
	}
	for _, id := range []string{"ha-review-1", "ha-debugger-1"} {
		require.NotEmpty(t, args[id])
		assert.NotContains(t, args[id], "--plugin-dir")
	}
}

// TestSpawnWarnsOfCodexTurnHooks: a spawn with a Codex worker warns, and
// never refuses, when Codex's turn hooks are not installed or cannot be
// checked, after the ctx hooks' warning; a spawn with none asks nothing.
func TestSpawnWarnsOfCodexTurnHooks(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		group           string
		ctx, turned     bool
		turnErr         error
		want            []string
		asked           bool
		withoutCtxCheck bool
	}{
		"not installed": {group: "review", ctx: true, want: []string{"Codex's turn hooks are not installed, so a Codex worker reports no item or stage: run `herdr-agentisan codex hooks --turn`"}, asked: true},
		"installed":     {group: "review", ctx: true, turned: true, asked: true},
		"not checkable": {group: "review", ctx: true, turnErr: errors.New("hooks.json is not JSON"), want: []string{"could not check Codex's turn hooks: hooks.json is not JSON"}, asked: true},
		"neither installed": {
			group: "review", want: []string{"Codex's ctx hooks are not installed", "Codex's turn hooks are not installed"}, asked: true,
		},
		"with no ctx check": {group: "review", withoutCtxCheck: true, want: []string{"Codex's turn hooks are not installed"}, asked: true},
		"no Codex worker":   {group: "coder"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			asked := false
			if !tc.withoutCtxCheck {
				f.svc.CodexHooks = func() (bool, error) { return tc.ctx, nil }
			}
			f.svc.CodexTurnHooks = func() (bool, error) { asked = true; return tc.turned, tc.turnErr }

			res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: tc.group, Count: 1})
			require.NoError(t, err)
			require.Len(t, res.Workers, 1)
			require.Len(t, res.Warnings, len(tc.want))
			for i, w := range tc.want {
				assert.Contains(t, res.Warnings[i], w)
			}
			assert.Equal(t, tc.asked, asked)
		})
	}
}

// TestSpawnGivesCodexNoTurnHooksPlugin: the plugin is Claude's; a Codex
// command that passes --settings gets none and needs no plugin checkout.
func TestSpawnGivesCodexNoTurnHooksPlugin(t *testing.T) {
	t.Parallel()
	f := newFixture(t, strings.Replace(teamConfig, "[projects.herdr-agentisan.groups.review]\n", "[projects.herdr-agentisan.groups.review]\nagent = { command = [\"codex\", \"--settings\", \"x\"] }\n", 1))

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "review", Count: 1})
	require.NoError(t, err)
	require.Len(t, res.Workers, 1)
	assert.Empty(t, res.Warnings)
	assert.NotContains(t, startArgs(f)["ha-review-1"], "--plugin-dir")
}

// TestUpWarnsOfCodexHooks: team up fills a Codex group too, and warns, never
// refusing, of its ctx hooks and its turn hooks when either is missing,
// as a spawn does (A42, A43). A group's own warning comes first, then the
// machine's: a Claude group left without the plugin's hooks before Codex's.
// A check that fails is said; a fill with no Codex asks nothing (NERD-5507).
func TestUpWarnsOfCodexHooks(t *testing.T) {
	t.Parallel()
	config := strings.Replace(teamConfig, "groups.review]\nworkers = 0", "groups.review]\nworkers = 1", 1)
	ownSettings := strings.Replace(config, "[projects.herdr-agentisan.groups.coder]\n", "[projects.herdr-agentisan.groups.coder]\nagent = { command = [\"claude\", \"--settings\", \"x\"] }\n", 1)
	for name, tc := range map[string]struct {
		config          string
		ctx, turned     bool
		ctxErr, turnErr error
		want            []string
		workers         int
	}{
		"neither installed":  {config: config, want: []string{"Codex's ctx hooks are not installed", "Codex's turn hooks are not installed"}},
		"a check that fails": {config: config, ctxErr: errors.New("hooks.json is not JSON"), turned: true, want: []string{"could not check Codex's ctx hooks: hooks.json is not JSON"}},
		"turn check fails":   {config: config, ctx: true, turnErr: errors.New("turn hooks unreadable"), want: []string{"could not check Codex's turn hooks: turn hooks unreadable"}},
		"no Codex group":     {config: teamConfig, workers: 3},
		"turn hooks missing": {config: config, ctx: true, want: []string{"Codex's turn hooks are not installed"}},
		"both installed":     {config: config, ctx: true, turned: true},
		"and the coders' own --settings": {config: ownSettings, want: []string{
			"coder's agent command passes a --settings of its own", "Codex's ctx hooks are not installed", "Codex's turn hooks are not installed",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := upFixture(t, tc.config)
			f.svc.Debugger.Root = t.TempDir() // a checkout without the Claude plugin
			asked := 0
			f.svc.CodexHooks = func() (bool, error) { asked++; return tc.ctx, tc.ctxErr }
			f.svc.CodexTurnHooks = func() (bool, error) { asked++; return tc.turned, tc.turnErr }

			res, err := f.svc.Up(t.Context(), workforce.UpRequest{})
			require.NoError(t, err)
			if tc.workers == 0 {
				require.Len(t, res.Workers, 4, "two coders, a QA and the Codex reviewer come up")
			} else {
				require.Len(t, res.Workers, tc.workers, "two coders and a QA, no Codex")
				assert.Zero(t, asked, "with no Codex in the fill, no hooks are asked about")
			}
			require.Len(t, res.Warnings, len(tc.want))
			for i, w := range tc.want {
				assert.Contains(t, res.Warnings[i], w)
			}
		})
	}
}
