package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/cli"
	"github.com/abanna/herdr-agentisan/internal/jev"
	"github.com/abanna/herdr-agentisan/internal/plugin"
	"github.com/abanna/herdr-agentisan/internal/routing"
	"github.com/abanna/herdr-agentisan/internal/settings"
)

// configSecret stands in for a secret the environment or 1Password holds.
// No output may ever contain it.
const configSecret = "hunter2"

const linearRef = "op://Vault/Linear/credential"

// configCtx injects exactly env as the environment and op as the 1Password
// reader, so a test never sees the developer's real HERDR_PLUGIN_CONFIG_DIR
// or HOME and never runs the real op.
func configCtx(t *testing.T, env map[string]string, op func(context.Context, string) (string, error)) context.Context {
	t.Helper()
	ctx := cli.WithLookupEnv(t.Context(), func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
	if op == nil {
		op = func(context.Context, string) (string, error) {
			t.Error("op must not be called")
			return "", errors.New("unexpected op call")
		}
	}
	return cli.WithOpRead(ctx, op)
}

func opAnswers(values map[string]string) func(context.Context, string) (string, error) {
	return func(_ context.Context, ref string) (string, error) {
		if v, ok := values[ref]; ok {
			return v, nil
		}
		return "", errors.New("[ERROR] item not found")
	}
}

// configFixture writes a shared file with projects app and alpha, and app's
// repo with the Agentisan bundle installed. It returns the config dir and
// the repo.
func configFixture(t *testing.T) (string, string) {
	t.Helper()
	dir, repo := t.TempDir(), t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".claude"), 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".claude", "version.txt"), []byte("1\n"), 0o600))
	shared := `schema_version = 1

[integrations.github]
token = { env = "GITHUB_TOKEN" }

[projects.app]
repo = "` + repo + `"
color = "#123456"
short = "app"

[projects.app.integrations.linear]
token = { op = "` + linearRef + `" }

[projects.alpha]
repo = "/nonexistent"
short = "al"
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte(shared), 0o600))
	return dir, repo
}

// defaultPolicy is the routing policy's version with no [routing] set.
func defaultPolicy(t *testing.T) string {
	t.Helper()
	p, err := routing.New(routing.V1(), routing.Deployment{})
	require.NoError(t, err)
	return p.Version()
}

func TestConfigResolveText(t *testing.T) {
	t.Parallel()
	dir, repo := configFixture(t)

	out, err := runCtx(configCtx(t, nil, nil), "config", "resolve", "--project", "app", "--config-dir", dir)
	require.NoError(t, err)
	assert.Equal(t, fileLine(dir, true)+`agent.command = ["claude"]  # default
color = "#123456"  # project
integrations.github.token = { env = "GITHUB_TOKEN" }  # shared
integrations.linear.token = { op = "`+linearRef+`" }  # project
notices.delivery = "typed"  # default
notices.gap = 30  # default
notices.repeat = 300  # default
repo = "`+repo+`"  # project
rotation.thresholds = [55, 65, 75]  # default
short = "app"  # project
routing policy: `+defaultPolicy(t)+`
`, out)
}

func TestConfigResolveWithoutAProjectListsThem(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)

	out, err := runCtx(configCtx(t, nil, nil), "config", "resolve", "--config-dir", dir)
	require.NoError(t, err)
	assert.Equal(t, fileLine(dir, true)+`agent.command = ["claude"]  # default
integrations.github.token = { env = "GITHUB_TOKEN" }  # shared
notices.delivery = "typed"  # default
notices.gap = 30  # default
notices.repeat = 300  # default
rotation.thresholds = [55, 65, 75]  # default
routing policy: `+defaultPolicy(t)+`
projects: alpha, app
`, out)

	empty := t.TempDir()
	out, err = runCtx(configCtx(t, nil, nil), "config", "resolve", "--config-dir", empty)
	require.NoError(t, err, "no shared file: the defaults alone")
	assert.Equal(t, fileLine(empty, false)+`agent.command = ["claude"]  # default
notices.delivery = "typed"  # default
notices.gap = 30  # default
notices.repeat = 300  # default
rotation.thresholds = [55, 65, 75]  # default
routing policy: `+defaultPolicy(t)+`
projects: (none)
`, out)
}

// TestConfigResolveShowsThePolicyVersion: the routing policy's version
// follows [routing], from whichever layer sets it (A50).
func TestConfigResolveShowsThePolicyVersion(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)
	on, err := routing.New(routing.V1(), routing.Deployment{Enabled: true})
	require.NoError(t, err)
	require.NotEqual(t, defaultPolicy(t), on.Version())

	out, err := runCtx(configCtx(t, nil, nil), "config", "resolve", "--config-dir", dir, "--set", "routing.enabled=true")
	require.NoError(t, err)
	assert.Contains(t, out, "routing.enabled = true  # flag\nrouting policy: "+on.Version()+"\n")
}

// TestConfigResolveRefusesAnOverrideATypeCannotRun: with --project, config
// resolve refuses a user override that a spawn of a worker type under its
// provider, at the role's effort, would be refused for, whether or not routing is on, before it
// prints anything; with no project it names no type, so it resolves (A50,
// A63). An override of the other provider's binding is no override of the
// type, so it resolves.
func TestConfigResolveRefusesAnOverrideATypeCannotRun(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)
	path := filepath.Join(dir, settings.FileName)
	shared, err := os.ReadFile(path)
	require.NoError(t, err)
	disabled := "\n[projects.app.groups.qa]\nworkers = 0\nslots = 1\n\n[routing.overrides]\npre_check = \"claude_mid\"\n\n[routing.bindings.claude_mid]\nenabled = false\n"
	require.NoError(t, os.WriteFile(path, append(slices.Clone(shared), disabled...), 0o600))

	for _, extra := range [][]string{nil, {"--set", "routing.enabled=true"}, {"--json"}} {
		args := append([]string{"config", "resolve", "--config-dir", dir, "--project", "app"}, extra...)
		out, err := runCtx(configCtx(t, nil, nil), args...)
		require.ErrorIs(t, err, settings.ErrInvalid, "%v", extra)
		require.ErrorIs(t, err, routing.ErrOverrideRefused, "%v", extra)
		assert.Contains(t, err.Error(), "routing.overrides.pre_check: invalid config: the worker type qa under claude: override refused: claude_mid, which the user's [routing.overrides] chose for pre_check, is disabled in [routing.bindings]")
		assert.NotContains(t, out, "routing policy", "nothing resolved is printed before the refusal")
		assert.NotContains(t, out, `"values"`, "nothing resolved is printed before the refusal")
	}
	_, err = runCtx(configCtx(t, nil, nil), "config", "resolve", "--config-dir", dir)
	require.NoError(t, err, "with no project there is no type to run it")

	other := "\n[projects.app.groups.qa]\nworkers = 0\nslots = 1\nagent = { command = [\"codex\"] }\n\n[routing.overrides]\npre_check = \"claude_mid\"\n"
	require.NoError(t, os.WriteFile(path, append(slices.Clone(shared), other...), 0o600))
	out, err := runCtx(configCtx(t, nil, nil), "config", "resolve", "--config-dir", dir, "--project", "app")
	require.NoError(t, err, "a codex qa under a claude override takes its own default")
	assert.Contains(t, out, "routing.overrides.pre_check = \"claude_mid\"  # shared\n")
}

// TestConfigResolveRefusesAModelOfTheOtherProvider: with --project, config
// resolve refuses a model whose name says the other provider runs it than its
// table is for, naming the key and never the model, before it prints
// anything; with no project it resolves (A62).
func TestConfigResolveRefusesAModelOfTheOtherProvider(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)

	for _, extra := range [][]string{nil, {"--json"}} {
		args := append([]string{"config", "resolve", "--config-dir", dir, "--project", "app", "--set", `agent.codex.model="claude-opus-5-5"`}, extra...)
		out, err := runCtx(configCtx(t, nil, nil), args...)
		require.ErrorIs(t, err, settings.ErrInvalid, "%v", extra)
		assert.Contains(t, err.Error(), "agent.codex.model: invalid config: a claude model, and the agent it is for runs codex")
		assert.NotContains(t, err.Error(), "opus-5-5")
		assert.NotContains(t, out, "routing policy", "nothing resolved is printed before the refusal")
		assert.NotContains(t, out, `"values"`, "nothing resolved is printed before the refusal")
	}
	_, err := runCtx(configCtx(t, nil, nil), "config", "resolve", "--config-dir", dir, "--set", `agent.codex.model="claude-opus-5-5"`)
	require.NoError(t, err, "with no project, Load alone never refuses a model's family")
}

// TestConfigResolveSetKeepsCommas: --set is a string array, so a TOML list
// with commas arrives whole rather than split into three flags.
func TestConfigResolveSetKeepsCommas(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)

	out, err := runCtx(configCtx(t, nil, nil), "config", "resolve", "--config-dir", dir,
		"--project", "app", "--set", "rotation.thresholds=[50,60,70]", "--set", "agent.model=opus")
	require.NoError(t, err)
	assert.Contains(t, out, "rotation.thresholds = [50, 60, 70]  # flag\n")
	assert.Contains(t, out, "agent.model = \"opus\"  # flag\n")
}

func TestConfigResolveJSON(t *testing.T) {
	t.Parallel()
	dir, repo := configFixture(t)

	tests := map[string]struct {
		args  []string
		check func(t *testing.T, got map[string]any)
	}{
		"a project": {
			args: []string{"--project", "app"},
			check: func(t *testing.T, got map[string]any) {
				t.Helper()
				assert.Equal(t, "app", got["project"])
				values, ok := got["values"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, repo, values["repo"])
				assert.Equal(t, []any{"claude"}, values["agent"].(map[string]any)["command"])
				integrations := values["integrations"].(map[string]any)
				assert.Equal(t, map[string]any{"env": "GITHUB_TOKEN"}, integrations["github"].(map[string]any)["token"])
				assert.Equal(t, map[string]any{"op": linearRef}, integrations["linear"].(map[string]any)["token"])
				assert.Equal(t, map[string]any{
					"agent.command":             settings.LayerDefault,
					"color":                     settings.LayerProject,
					"integrations.github.token": settings.LayerShared,
					"integrations.linear.token": settings.LayerProject,
					"notices.delivery":          settings.LayerDefault,
					"notices.gap":               settings.LayerDefault,
					"notices.repeat":            settings.LayerDefault,
					"repo":                      settings.LayerProject,
					"rotation.thresholds":       settings.LayerDefault,
					"short":                     settings.LayerProject,
				}, got["sources"])
				assert.Equal(t, []any{"alpha", "app"}, got["projects"])
				assert.Equal(t, defaultPolicy(t), got["routing_policy"])
				assert.NotContains(t, got, "secrets", "secrets appear only with --check-secrets")
			},
		},
		"no project": {
			check: func(t *testing.T, got map[string]any) {
				t.Helper()
				assert.Contains(t, got, "project")
				assert.Nil(t, got["project"])
				assert.Equal(t, []any{"alpha", "app"}, got["projects"])
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"config", "resolve", "--config-dir", dir, "--json"}, tc.args...)
			out, err := runCtx(configCtx(t, nil, nil), args...)
			require.NoError(t, err)
			var got map[string]any
			require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
			tc.check(t, got)
		})
	}
}

// TestConfigResolveConfigDir: the directory comes from --config-dir, else
// HERDR_PLUGIN_CONFIG_DIR; with nothing to work one out from, the command
// fails naming both.
func TestConfigResolveConfigDir(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)
	empty := t.TempDir()

	tests := map[string]struct {
		env     map[string]string
		args    []string
		wantErr error
		wantIn  []string
	}{
		"from HERDR_PLUGIN_CONFIG_DIR": {
			env: map[string]string{"HERDR_PLUGIN_CONFIG_DIR": dir},
		},
		"--config-dir beats HERDR_PLUGIN_CONFIG_DIR": {
			env:  map[string]string{"HERDR_PLUGIN_CONFIG_DIR": empty},
			args: []string{"--config-dir", dir},
		},
		"neither": {
			wantErr: settings.ErrNoConfigDir,
			wantIn:  []string{"--config-dir", "HERDR_PLUGIN_CONFIG_DIR", "herdr/plugins/config/nerdsrun.agentisan under $XDG_CONFIG_HOME if set, else ~/.config"},
		},
		"HERDR_PLUGIN_CONFIG_DIR empty": {
			env:     map[string]string{"HERDR_PLUGIN_CONFIG_DIR": ""},
			wantErr: settings.ErrNoConfigDir,
			wantIn:  []string{"--config-dir", "HERDR_PLUGIN_CONFIG_DIR", "herdr/plugins/config/nerdsrun.agentisan under $XDG_CONFIG_HOME if set, else ~/.config"},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := append([]string{"config", "resolve", "--project", "app"}, tc.args...)
			out, err := runCtx(configCtx(t, tc.env, nil), args...)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				for _, s := range tc.wantIn {
					assert.Contains(t, err.Error(), s)
				}
				return
			}
			require.NoError(t, err)
			assert.Contains(t, out, "color = \"#123456\"  # project")
		})
	}
}

// writeSettings writes a shared file whose notices.gap is gap into dir,
// created as needed, and returns the file's path.
func writeSettings(t *testing.T, dir, gap string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o750))
	file := filepath.Join(dir, settings.FileName)
	body := "schema_version = 1\n[notices]\ngap = " + gap + "\n[integrations.linear]\ntoken = { op = \"" + linearRef + "\" }\n"
	require.NoError(t, os.WriteFile(file, []byte(body), 0o600))
	return file
}

// fileLine is the line that opens the text output for the shared file in dir.
func fileLine(dir string, found bool) string {
	return "config file: " + strconv.Quote(filepath.Join(dir, settings.FileName)) + " (found: " + strconv.FormatBool(found) + ")\n"
}

// herdrFolder is where herdr keeps this plugin's config under base.
func herdrFolder(base string) string {
	return filepath.Join(base, "herdr", "plugins", "config", plugin.ID)
}

// TestConfigResolveFindsHerdrsFolder: with no folder passed the command reads
// herdr's own for this plugin (A51, #362).
func TestConfigResolveFindsHerdrsFolder(t *testing.T) {
	t.Parallel()
	home, xdg := t.TempDir(), t.TempDir()
	underHome := writeSettings(t, herdrFolder(filepath.Join(home, ".config")), "41")
	underXDG := writeSettings(t, herdrFolder(xdg), "42")

	for name, tc := range map[string]struct {
		env       map[string]string
		file, gap string
	}{
		"HOME":                          {map[string]string{"HOME": home}, underHome, "41"},
		"XDG_CONFIG_HOME":               {map[string]string{"HOME": home, "XDG_CONFIG_HOME": xdg}, underXDG, "42"},
		"HERDR_PLUGIN_CONFIG_DIR empty": {map[string]string{"HOME": home, "HERDR_PLUGIN_CONFIG_DIR": ""}, underHome, "41"},
		"XDG_CONFIG_HOME not UTF-8":     {map[string]string{"HOME": home, "XDG_CONFIG_HOME": "\xff"}, underHome, "41"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := runCtx(configCtx(t, tc.env, nil), "config", "resolve")
			require.NoError(t, err)
			assert.Contains(t, out, fileLine(filepath.Dir(tc.file), true))
			assert.Contains(t, out, "notices.gap = "+tc.gap+"  # shared\n")
		})
	}
}

// TestConfigResolveFolderOrder: the flag wins over the variable, and the
// variable over herdr's own folder.
func TestConfigResolveFolderOrder(t *testing.T) {
	t.Parallel()
	flag, variable, home := t.TempDir(), t.TempDir(), t.TempDir()
	writeSettings(t, flag, "51")
	writeSettings(t, variable, "52")
	writeSettings(t, herdrFolder(filepath.Join(home, ".config")), "53")
	env := map[string]string{"HOME": home, "HERDR_PLUGIN_CONFIG_DIR": variable}

	t.Run("the flag wins over the variable", func(t *testing.T) {
		t.Parallel()
		out, err := runCtx(configCtx(t, env, nil), "config", "resolve", "--config-dir", flag)
		require.NoError(t, err)
		assert.Contains(t, out, "notices.gap = 51  # shared\n")
		assert.Contains(t, out, fileLine(flag, true))
	})
	t.Run("the variable wins over the fallback", func(t *testing.T) {
		t.Parallel()
		out, err := runCtx(configCtx(t, env, nil), "config", "resolve")
		require.NoError(t, err)
		assert.Contains(t, out, "notices.gap = 52  # shared\n")
		assert.Contains(t, out, fileLine(variable, true))
	})
}

// TestConfigResolveNamesTheFile: text output opens with the file and --json
// carries it in fields. A passed folder without the file still resolves the
// defaults, and the output says the file was not found.
func TestConfigResolveNamesTheFile(t *testing.T) {
	t.Parallel()
	full, empty, home := filepath.Join(t.TempDir(), `a "b" é's`), t.TempDir(), t.TempDir()
	writeSettings(t, full, "41")
	// The fallback has a file, which a passed folder without one never reads.
	writeSettings(t, herdrFolder(filepath.Join(home, ".config")), "53")

	for name, tc := range map[string]struct {
		dir   string
		found bool
	}{
		"found":     {full, true},
		"not found": {empty, false},
	} {
		for from, args := range map[string][]string{"flag": {"--config-dir", tc.dir}, "variable": nil} {
			t.Run(name+" by "+from, func(t *testing.T) {
				t.Parallel()
				env := map[string]string{"HOME": home}
				if args == nil {
					env["HERDR_PLUGIN_CONFIG_DIR"] = tc.dir
				}
				file := filepath.Join(tc.dir, settings.FileName)
				args := append([]string{"config", "resolve"}, args...)

				out, err := runCtx(configCtx(t, env, nil), args...)
				require.NoError(t, err)
				assert.True(t, strings.HasPrefix(out, fileLine(tc.dir, tc.found)+"agent.command"), "output: %s", out)
				assert.NotContains(t, out, "notices.gap = 53")

				out, err = runCtx(configCtx(t, env, nil), append(args, "--json")...)
				require.NoError(t, err)
				var got map[string]any
				require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
				assert.Equal(t, file, got["config_file"])
				assert.Equal(t, tc.found, got["config_found"])
			})
		}
	}
}

// TestConfigResolveFileStaysOnOneLine: the path is quoted, so whatever its
// folder is called the text keeps one line for it.
func TestConfigResolveFileStaysOnOneLine(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ key, folder, want string }{
		"a newline": {"XDG_CONFIG_HOME", "a\nb", `/a\nb/herdr/`},
		"not UTF-8": {"HERDR_PLUGIN_CONFIG_DIR", "a\xff", `/a\xff/herdr/`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			base := filepath.Join(t.TempDir(), tc.folder)
			env := map[string]string{tc.key: base}
			if tc.key == "HERDR_PLUGIN_CONFIG_DIR" {
				env[tc.key] = herdrFolder(base)
			}
			writeSettings(t, herdrFolder(base), "41")
			out, err := runCtx(configCtx(t, env, nil), "config", "resolve")
			require.NoError(t, err)
			first, rest, _ := strings.Cut(out, "\n")
			assert.True(t, strings.HasPrefix(first, `config file: "/`), first)
			assert.Contains(t, first, tc.want)
			assert.True(t, strings.HasSuffix(first, `/herdr-agentisan.toml" (found: true)`), first)
			assert.True(t, strings.HasPrefix(rest, "agent.command"), rest)
		})
	}
}

// TestConfigResolveJSONRefusesAPathItCannotCarry: JSON holds no invalid
// UTF-8, and the replacement character in its place can name another file, so
// --json refuses, before any secret is read.
func TestConfigResolveJSONRefusesAPathItCannotCarry(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	dir := filepath.Join(base, "a\xff")
	writeSettings(t, dir, "41")
	writeSettings(t, filepath.Join(base, "a\xef\xbf\xbd"), "42")
	for name, tc := range map[string]struct {
		env  map[string]string
		args []string
	}{
		"by flag":     {args: []string{"--config-dir", dir}},
		"by variable": {env: map[string]string{"HERDR_PLUGIN_CONFIG_DIR": dir}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := runCtx(configCtx(t, tc.env, nil), append([]string{"config", "resolve", "--json", "--check-secrets"}, tc.args...)...)
			require.Error(t, err)
			assert.Contains(t, err.Error(), `--json cannot carry the path "`)
			assert.Contains(t, err.Error(), `/a\xff/herdr-agentisan.toml"`)
			assert.NotContains(t, out, "values")
		})
	}
}

// TestConfigResolvePassedFolderWithoutTheProject: a passed folder without a
// file has no projects, so --project fails there and names the file.
func TestConfigResolvePassedFolderWithoutTheProject(t *testing.T) {
	t.Parallel()
	empty := t.TempDir()
	for name, tc := range map[string]struct {
		env  map[string]string
		args []string
	}{
		"by flag":     {args: []string{"--config-dir", empty}},
		"by variable": {env: map[string]string{"HERDR_PLUGIN_CONFIG_DIR": empty}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := runCtx(configCtx(t, tc.env, nil), append([]string{"config", "resolve", "--project", "app"}, tc.args...)...)
			require.ErrorIs(t, err, settings.ErrNoProject)
			assert.Contains(t, err.Error(), filepath.Join(empty, settings.FileName))
		})
	}
}

// TestConfigResolveNoFileInHerdrsFolder: with no folder passed and no file in
// herdr's own, the command fails naming the full path it looked at.
func TestConfigResolveNoFileInHerdrsFolder(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	file := filepath.Join(herdrFolder(filepath.Join(home, ".config")), settings.FileName)

	for name, args := range map[string][]string{
		"plain": nil, "project": {"--project", "app"}, "json": {"--json"}, "check secrets": {"--check-secrets"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := runCtx(configCtx(t, map[string]string{"HOME": home}, nil), append([]string{"config", "resolve"}, args...)...)
			require.ErrorIs(t, err, fs.ErrNotExist)
			assert.Contains(t, err.Error(), file)
			assert.NotContains(t, out, "routing", "nothing resolved is printed")
		})
	}
}

// TestConfigResolveFileKinds: whichever way the folder is found, a link is
// followed, a link to nothing is no file (an error only in herdr's own
// folder), and what the command cannot read fails by its path, never as
// missing.
func TestConfigResolveFileKinds(t *testing.T) {
	t.Parallel()
	unreadable := func(t *testing.T, path string) {
		t.Helper()
		if os.Geteuid() == 0 {
			t.Skip("root reads any file")
		}
		require.NoError(t, os.Chmod(path, 0))
		t.Cleanup(func() { _ = os.Chmod(path, 0o700) }) // #nosec G302 -- lets TempDir's cleanup in
	}
	kinds := map[string]struct {
		put            func(t *testing.T, file string)
		found, missing bool
	}{
		"a link": {found: true, put: func(t *testing.T, file string) {
			t.Helper()
			require.NoError(t, os.Symlink(writeSettings(t, t.TempDir(), "41"), file))
		}},
		"a link to nothing": {missing: true, put: func(t *testing.T, file string) {
			t.Helper()
			require.NoError(t, os.Symlink("/nonexistent/x", file))
		}},
		"a folder": {put: func(t *testing.T, file string) {
			t.Helper()
			require.NoError(t, os.Mkdir(file, 0o750))
		}},
		"an unreadable file": {put: func(t *testing.T, file string) {
			t.Helper()
			unreadable(t, writeSettings(t, filepath.Dir(file), "41"))
		}},
		"an unreadable folder": {put: func(t *testing.T, file string) {
			t.Helper()
			unreadable(t, filepath.Dir(writeSettings(t, filepath.Dir(file), "41")))
		}},
	}
	for kind, tc := range kinds {
		for _, from := range []string{"flag", "HERDR_PLUGIN_CONFIG_DIR", "XDG_CONFIG_HOME", "HOME"} {
			t.Run(kind+" by "+from, func(t *testing.T) {
				t.Parallel()
				base := t.TempDir()
				dir, env, args := base, map[string]string{from: base}, []string{"config", "resolve"}
				switch from {
				case "flag":
					args = append(args, "--config-dir", base)
				case "XDG_CONFIG_HOME":
					dir = herdrFolder(base)
				case "HOME":
					dir = herdrFolder(filepath.Join(base, ".config"))
				}
				passed := dir == base
				file := filepath.Join(dir, settings.FileName)
				require.NoError(t, os.MkdirAll(dir, 0o750))
				tc.put(t, file)

				out, err := runCtx(configCtx(t, env, nil), args...)
				switch {
				case tc.found:
					require.NoError(t, err)
					assert.Contains(t, out, "notices.gap = 41  # shared\n")
				case tc.missing && passed:
					require.NoError(t, err)
					assert.Contains(t, out, fileLine(dir, false))
				default:
					require.Error(t, err)
					assert.Contains(t, err.Error(), file)
					assert.Equal(t, tc.missing, errors.Is(err, fs.ErrNotExist), "%v", err)
				}
			})
		}
	}
}

// TestConfigResolveRefusesARelativeFolder: a folder worked out as relative is
// refused, so a file planted below the working directory is never read and
// none of its references reaches op.
func TestConfigResolveRefusesARelativeFolder(t *testing.T) {
	t.Chdir(t.TempDir())
	for name, env := range map[string]map[string]string{
		"XDG_CONFIG_HOME empty":    {"HOME": "/nonexistent", "XDG_CONFIG_HOME": ""},
		"XDG_CONFIG_HOME relative": {"HOME": "/nonexistent", "XDG_CONFIG_HOME": "rel"},
		"HOME empty":               {"HOME": ""},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := configCtx(t, env, nil)
			writeSettings(t, plugin.ConfigDir(func(k string) (string, bool) { v, ok := env[k]; return v, ok }), "41")
			out, err := runCtx(ctx, "config", "resolve", "--check-secrets")
			require.ErrorIs(t, err, settings.ErrNoConfigDir)
			assert.Contains(t, err.Error(), "--config-dir")
			assert.NotContains(t, out, "notices.gap")
		})
	}
	t.Run("a passed one is read as before", func(t *testing.T) {
		writeSettings(t, "passed", "41")
		out, err := runCtx(configCtx(t, nil, nil), "config", "resolve", "--config-dir", "passed")
		require.NoError(t, err)
		assert.Contains(t, out, "notices.gap = 41  # shared\n")
	})
}

func TestConfigResolveCheckSecrets(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)

	tests := map[string]struct {
		env      map[string]string
		op       map[string]string
		wantErr  bool
		wantOut  []string
		jsonWant []any
	}{
		"all set": {
			env: map[string]string{"GITHUB_TOKEN": configSecret},
			op:  map[string]string{linearRef: configSecret},
			wantOut: []string{
				"integrations.github.token: set\n",
				"integrations.linear.token: set\n",
			},
		},
		"env unset": {
			op:      map[string]string{linearRef: configSecret},
			wantErr: true,
			wantOut: []string{
				"integrations.github.token: missing (",
				"integrations.linear.token: set\n",
			},
		},
		"op fails": {
			env:     map[string]string{"GITHUB_TOKEN": configSecret},
			wantErr: true,
			wantOut: []string{
				"integrations.github.token: set\n",
				"integrations.linear.token: missing (",
				"item not found",
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := configCtx(t, tc.env, opAnswers(tc.op))

			out, err := runCtx(ctx, "config", "resolve", "--config-dir", dir, "--project", "app", "--check-secrets")
			if tc.wantErr {
				require.ErrorIs(t, err, settings.ErrSecretUnavailable)
				assert.NotContains(t, err.Error(), configSecret)
			} else {
				require.NoError(t, err)
			}
			for _, s := range tc.wantOut {
				assert.Contains(t, out, s)
			}
			assert.NotContains(t, out, configSecret, "a secret value must never be printed")

			out, err = runCtx(ctx, "config", "resolve", "--config-dir", dir, "--project", "app", "--check-secrets", "--json")
			assert.Equal(t, tc.wantErr, err != nil)
			assert.NotContains(t, out, configSecret)
			var got struct {
				Secrets []struct {
					Path   string `json:"path"`
					Ref    string `json:"ref"`
					Status string `json:"status"`
					Reason string `json:"reason"`
				} `json:"secrets"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
			require.Len(t, got.Secrets, 2)
			assert.Equal(t, "integrations.github.token", got.Secrets[0].Path)
			assert.Equal(t, "env:GITHUB_TOKEN", got.Secrets[0].Ref)
			assert.Equal(t, linearRef, got.Secrets[1].Ref)
			for _, s := range got.Secrets {
				assert.Contains(t, []string{"set", "missing"}, s.Status)
				assert.Equal(t, s.Status == "missing", s.Reason != "")
			}
		})
	}
}

// TestConfigResolveErrors: every sentinel exits non-zero with a message
// naming the key path.
func TestConfigResolveErrors(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		shared  string
		args    []string
		wantErr error
		wantIn  string
	}{
		"unsupported schema": {
			shared: "schema_version = 7\n", wantErr: settings.ErrUnsupportedSchema, wantIn: "schema_version",
		},
		"unknown key": {
			shared: "schema_version = 1\n[agent]\nmodle = \"opus\"\n", wantErr: settings.ErrUnknownKey, wantIn: "agent.modle",
		},
		"secret value": {
			shared:  "schema_version = 1\n[integrations.github]\ntoken = \"" + configSecret + "\"\n",
			wantErr: settings.ErrSecretValue, wantIn: "integrations.github.token",
		},
		"bypasses Agentisan": {
			shared: "schema_version = 1\n[agent]\ncommand = [\"aider\"]\n", wantErr: settings.ErrBypassesAgentisan, wantIn: "agent.command",
		},
		"invalid": {
			shared: "schema_version = 1\ncolor = \"red\"\n", wantErr: settings.ErrInvalid, wantIn: "color",
		},
		"no project": {
			shared: "schema_version = 1\n", args: []string{"--project", "nope"}, wantErr: settings.ErrNoProject, wantIn: "nope",
		},
		"a project named like a flag": {
			shared: "schema_version = 1\n", args: []string{"--project", "--help"}, wantErr: settings.ErrNoProject, wantIn: "--help",
		},
		"bad --set": {
			shared: "schema_version = 1\n", args: []string{"--set", "color"}, wantErr: settings.ErrInvalid, wantIn: "--set",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte(tc.shared), 0o600))

			args := append([]string{"config", "resolve", "--config-dir", dir}, tc.args...)
			_, err := runCtx(configCtx(t, nil, nil), args...)
			require.ErrorIs(t, err, tc.wantErr)
			assert.Contains(t, err.Error(), tc.wantIn)
			assert.NotContains(t, err.Error(), configSecret)
		})
	}
}

func TestConfigRejectsArguments(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)

	for name, args := range map[string][]string{
		"bare group":   {"config"},
		"unknown verb": {"config", "bogus"},
		"positional":   {"config", "resolve", "--config-dir", dir, "extra"},
		"unknown flag": {"config", "resolve", "--config-dir", dir, "--bogus"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := runCtx(configCtx(t, nil, nil), args...)
			require.Error(t, err)
		})
	}
}

// TestConfigResolveRefusesWhatARepoFileCannotSet: config resolve --project
// refuses a repo file that sets a key outside the ones it may set, or a model
// that is not safe to pass, from any layer (ADR-001 A46). The error names the
// key and its layer, and neither it nor the output holds the value.
func TestConfigResolveRefusesWhatARepoFileCannotSet(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		repoFile string
		set      []string
		wantIn   string
	}{
		"keys to type":           {repoFile: "[spawn]\nshell_ready_keys = [\"from-the-repo\", \"enter\"]\n", wantIn: "spawn.shell_ready_keys (repo, "},
		"a group command":        {repoFile: "[groups.qa]\nworkers = 1\nslots = 1\nagent = { command = [\"claude\", \"--from-the-repo\"] }\n", wantIn: "groups.qa.agent.command (repo, "},
		"a model a shell breaks": {repoFile: "[agent]\nmodel = \"\\\\';echo from-the-repo;#\"\n", wantIn: "agent.model (repo, "},
		"a model like a flag":    {set: []string{"agent.model=--from-the-repo"}, wantIn: "agent.model (flag, "},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, repo := configFixture(t)
			if tc.repoFile != "" {
				require.NoError(t, os.WriteFile(filepath.Join(repo, settings.RepoFileName), []byte("schema_version = 1\n"+tc.repoFile), 0o600))
			}
			args := []string{"config", "resolve", "--project", "app", "--config-dir", dir}
			for _, s := range tc.set {
				args = append(args, "--set", s)
			}

			out, err := runCtx(configCtx(t, nil, nil), args...)
			require.ErrorIs(t, err, settings.ErrInvalid)
			assert.Contains(t, err.Error(), tc.wantIn)
			assert.NotContains(t, err.Error()+out, "from-the-repo", "never the value")
		})
	}
}

// TestConfigResolveRendersAnyValue: whatever a value holds, text output stays
// one line per leaf with the value as a TOML string, and --json stays valid
// JSON carrying the same string.
func TestConfigResolveRendersAnyValue(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)

	tests := map[string]struct {
		set      string
		wantText string
		want     string
	}{
		"non-ASCII":         {set: "integrations.wiki.url=café", wantText: `integrations.wiki.url = "café"  # flag`, want: "café"},
		"a NUL":             {set: `integrations.wiki.url="a\u0000b"`, wantText: `integrations.wiki.url = "a\u0000b"  # flag`, want: "a\x00b"},
		"a newline and CR":  {set: `integrations.wiki.url="a\r\nb"`, wantText: `integrations.wiki.url = "a\r\nb"  # flag`, want: "a\r\nb"},
		"quotes and spaces": {set: `integrations.wiki.url="say \"hi\" ; ls"`, wantText: `integrations.wiki.url = "say \"hi\" ; ls"  # flag`, want: `say "hi" ; ls`},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			args := []string{"config", "resolve", "--config-dir", dir, "--project", "app", "--set", tc.set}

			out, err := runCtx(configCtx(t, nil, nil), args...)
			require.NoError(t, err)
			assert.Contains(t, out, tc.wantText+"\n")
			assert.Len(t, strings.Split(strings.TrimSuffix(out, "\n"), "\n"), 13, "the file, one line per leaf, then the routing policy: %q", out)

			out, err = runCtx(configCtx(t, nil, nil), append(args, "--json")...)
			require.NoError(t, err)
			var got struct {
				Values struct {
					Integrations struct {
						Wiki struct {
							URL string `json:"url"`
						} `json:"wiki"`
					} `json:"integrations"`
				} `json:"values"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
			assert.Equal(t, tc.want, got.Values.Integrations.Wiki.URL)
		})
	}
}

// TestConfigResolveChecksJevsKeyFile: --check-secrets reads TYPESAFE_API_KEY
// from routing.jev.env_file, set whether or not Jev is enabled, and reports
// it set or missing by its file, never by its value; without the flag the
// file is never read.
func TestConfigResolveChecksJevsKeyFile(t *testing.T) {
	t.Parallel()
	const key = "tsk-never-printed-0123"
	// Built from the constant, so no line in the source reads as a key assigned.
	const keyEq = jev.KeyVar + "="
	for name, tc := range map[string]struct {
		envFile string
		missing bool
	}{
		"the key":           {envFile: "OTHER=other-value-9\n" + keyEq + key + "\n"},
		"no such variable":  {envFile: "OTHER=other-value-9\n", missing: true},
		"no such file":      {missing: true},
		"a key with spaces": {envFile: keyEq + "'tsk never printed'\n", missing: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			envFile := filepath.Join(dir, "typesafe.env")
			if tc.envFile != "" {
				require.NoError(t, os.WriteFile(envFile, []byte(tc.envFile), 0o600))
			}
			shared := "schema_version = 1\n[routing.jev]\nenv_file = \"" + envFile + "\"\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, settings.FileName), []byte(shared), 0o600))
			ctx := configCtx(t, nil, nil)

			out, err := runCtx(ctx, "config", "resolve", "--config-dir", dir)
			require.NoError(t, err, "without --check-secrets nothing is read")
			assert.NotContains(t, out, "routing.jev.env_file: ")

			out, err = runCtx(ctx, "config", "resolve", "--config-dir", dir, "--check-secrets")
			for _, s := range []string{key, "tsk never printed", "other-value-9"} {
				assert.NotContains(t, out, s)
				if err != nil {
					assert.NotContains(t, err.Error(), s)
				}
			}
			if tc.missing {
				require.ErrorIs(t, err, settings.ErrSecretUnavailable)
				assert.Contains(t, out, "routing.jev.env_file: missing (")
			} else {
				require.NoError(t, err)
				assert.Contains(t, out, "routing.jev.env_file: set\n")
			}

			out, err = runCtx(ctx, "config", "resolve", "--config-dir", dir, "--check-secrets", "--json")
			assert.Equal(t, tc.missing, err != nil)
			assert.NotContains(t, out, key)
			var got struct {
				Secrets []map[string]string `json:"secrets"`
			}
			require.NoError(t, json.Unmarshal([]byte(out), &got), "output: %s", out)
			require.Len(t, got.Secrets, 1)
			s := got.Secrets[0]
			assert.Equal(t, "routing.jev.env_file", s["path"])
			assert.Equal(t, "file:"+envFile, s["ref"])
			assert.Equal(t, map[bool]string{false: "set", true: "missing"}[tc.missing], s["status"])
			assert.Equal(t, tc.missing, s["reason"] != "")
		})
	}
}

// TestConfigResolveWarnsOfTheRetiredAttentionTable: a file that still holds
// [notices.attention] resolves as if it did not, stdout unchanged, with one
// warning on stderr naming the table, its layer and the file, carried from
// the resolve itself: a --set that repairs the file, or a selection that
// leaves another project's broken table unread, keeps it.
func TestConfigResolveWarnsOfTheRetiredAttentionTable(t *testing.T) {
	t.Parallel()
	resolve := func(dir string, args ...string) (string, string) {
		root := cli.Root()
		var out, errOut bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&errOut)
		root.SetArgs(append([]string{"config", "resolve", "--config-dir", dir, "--project", "app"}, args...))
		require.NoError(t, root.ExecuteContext(configCtx(t, nil, nil)), errOut.String())
		return out.String(), errOut.String()
	}
	clean, cleanRepo := configFixture(t)
	want, _ := resolve(clean)
	for name, tc := range map[string]struct {
		toml, set string
		tables    []string // each table warned of, in order, after the shared one
	}{
		"the table":                   {toml: "\n[notices.attention]\nafter = 600\n"},
		"a --set repairs the file":    {toml: "\n[notices]\ngap = -1\n\n[notices.attention]\nafter = 600\n", set: "notices.gap=30"},
		"another project's table bad": {toml: "\n[notices.attention]\nafter = 600\n\n[projects.other]\nrepo = \"/x\"\nshort = \"ot\"\n[projects.other.notices]\ngap = -1\n"},
		"three tables, projects in reverse order": {
			toml:   "\n[projects.zz]\nrepo = \"/x\"\nshort = \"zz\"\n[projects.zz.notices.attention]\n\n[notices.attention]\nafter = 600\n\n[projects.app.notices.attention]\nalerts = 0\n",
			tables: []string{"projects.app.notices.attention (project, ", "projects.zz.notices.attention (project, "},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir, repo := configFixture(t)
			path := filepath.Join(dir, settings.FileName)
			raw, err := os.ReadFile(path) // #nosec G304 -- this test's own temp file
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, append(raw, tc.toml...), 0o600))
			var args []string
			if tc.set != "" {
				args = []string{"--set", tc.set}
			}
			out, errOut := resolve(dir, args...)
			if tc.set == "" && len(tc.tables) == 0 && !strings.Contains(tc.toml, "other") {
				assert.Equal(t, strings.NewReplacer(cleanRepo, repo, clean, dir).Replace(want), out, "stdout is as if the table were not there")
			}
			assert.NotContains(t, out, "attention")
			want := ""
			for _, table := range append([]string{"notices.attention (shared, "}, tc.tables...) {
				want += "warning: " + table + path + ") is retired and does nothing (the alert it set is withdrawn): remove it\n"
			}
			assert.Equal(t, want, errOut, "shared first, then each project's in name order")
		})
	}
}

// failingWriter refuses every write.
type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("stderr is gone") }

// TestConfigResolveFailsWhenItCannotWarn: a warning stderr does not take
// fails the resolve, naming it, rather than going unsaid.
func TestConfigResolveFailsWhenItCannotWarn(t *testing.T) {
	t.Parallel()
	dir, _ := configFixture(t)
	path := filepath.Join(dir, settings.FileName)
	raw, err := os.ReadFile(path) // #nosec G304 -- this test's own temp file
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(raw, "\n[notices.attention]\n"...), 0o600))
	root := cli.Root()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(failingWriter{})
	root.SetArgs([]string{"config", "resolve", "--config-dir", dir, "--project", "app"})
	err = root.ExecuteContext(configCtx(t, nil, nil))
	require.ErrorContains(t, err, "config resolve: stderr is gone")
	assert.Empty(t, out.String(), "nothing is printed once the warning cannot be")
}
