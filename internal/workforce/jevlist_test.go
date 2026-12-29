package workforce_test

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/jev"
	"github.com/abanna/herdr-agentisan/internal/routing"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/workforce"
	"github.com/abanna/herdr-agentisan/skills"
)

// duringJev is a fakeJev that runs during before it answers: a change made
// while Jev is asked.
type duringJev struct {
	*fakeJev
	during func()
}

func (j duringJev) Ask(ctx context.Context, envFile string, body []byte, timeout time.Duration) (jev.Answer, error) {
	j.during()
	return j.fakeJev.Ask(ctx, envFile, body, timeout)
}

// skillCodes is every code in the item of the shipped SKILL.md that starts
// with start, up to the next item.
func skillCodes(t *testing.T, start string) []string {
	t.Helper()
	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	_, item, ok := strings.Cut(string(page), start)
	require.True(t, ok, start)
	item, _, _ = strings.Cut(item, "\n- ")
	var out []string
	for _, m := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(item, -1) {
		out = append(out, m[1])
	}
	return out
}

// rewrite replaces old with next in f's configuration.
func rewrite(t *testing.T, f *fixture, old, next string) {
	t.Helper()
	path := filepath.Join(f.config, settings.FileName)
	raw, err := os.ReadFile(path) //nolint:gosec // the test's own temp file
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(string(raw), old, next)), 0o600))
}

// TestSkillJevListMatchesTheCode: the skill's Jev bullet names the refusals
// a coder spawn can answer after it asked Jev, a billed request (A57, #219).
// Each listed code is reached after exactly one ask, by a change made while
// Jev is asked or a startup prompt. Every other refusal is reached with
// none, the call's conditions met where the code allows.
func TestSkillJevListMatchesTheCode(t *testing.T) {
	t.Parallel()
	const coder = "[projects.herdr-agentisan.groups.coder]\n"
	prefers := jevTask()
	prefers.ProviderPreference = "claude"
	long := strings.Repeat("a", 20)
	tests := map[string]struct {
		config string
		req    workforce.SpawnRequest
		prep   func(t *testing.T, f *fixture)
		during func(t *testing.T, f *fixture)
		want   error
	}{
		"spawn_prompt": {
			req:  workforce.SpawnRequest{Provider: "codex"},
			prep: func(_ *testing.T, f *fixture) { f.h.screen = "Trust this folder?" },
			want: workforce.ErrSpawnPrompt,
		},
		"slot_cap": {
			req: workforce.SpawnRequest{Count: 3},
			during: func(_ *testing.T, f *fixture) {
				f.h.addTab(f.ws, "ha-coder-7", "claude", "working")
			}, want: workforce.ErrSlotCap,
		},
		"unknown_group": {during: func(t *testing.T, f *fixture) { rewrite(t, f, coder, "[projects.herdr-agentisan.groups.other]\n") }, want: workforce.ErrUnknownGroup},
		"unknown_project": {
			req:    workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}},
			during: func(t *testing.T, f *fixture) { rewrite(t, f, "projects.herdr-agentisan", "projects.other") }, want: workforce.ErrUnknownProject,
		},
		"config_invalid": {during: func(t *testing.T, f *fixture) { rewrite(t, f, "schema_version = 1", "schema_version = [") }, want: workforce.ErrConfig},
		"bypasses_agentisan": {
			during: func(t *testing.T, f *fixture) {
				rewrite(t, f, coder, coder+"agent = { command = [\"claude\", \"--bare\"] }\n")
			}, want: settings.ErrBypassesAgentisan,
		},
		"preflight_failed": {
			during: func(t *testing.T, f *fixture) {
				repo := t.TempDir()
				marker := filepath.Join(repo, filepath.FromSlash(settings.BundleMarker))
				require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o750))
				require.NoError(t, os.WriteFile(marker, []byte("1\n"), 0o600))
				rewrite(t, f, f.repo, repo)
			}, want: workforce.ErrPreflight,
		},
		"unknown_role":      {req: workforce.SpawnRequest{Group: "ops"}, want: routing.ErrUnknownRole},
		"override_refused":  {req: workforce.SpawnRequest{Model: "claude_premium"}, want: routing.ErrOverrideRefused},
		"routing_blocked":   {config: jevOn + "\n[routing.bindings.claude_mid]\nenabled = false\n", want: routing.ErrBlocked},
		"provider_mismatch": {req: workforce.SpawnRequest{Provider: "codex", Task: prefers}, want: routing.ErrProviderMismatch},
		"provider_refused":  {req: workforce.SpawnRequest{Group: "review", Provider: "claude"}, want: settings.ErrProviderRefused},
		// Only a coder asks Jev, and a coder's id always fits herdr's 32
		// characters (a short code is at most 8): only a group no routing
		// role has, so with routing off, makes too long an id.
		"invalid_id": {
			config: strings.Replace(teamConfig, `short = "ha"`, `short = "hahahaha"`, 1) + "\n[projects.herdr-agentisan.groups." + long + "]\nworkers = 0\nslots = 1\n",
			req:    workforce.SpawnRequest{Group: long},
			prep: func(_ *testing.T, f *fixture) {
				elsewhere := f.h.addWorkspace("elsewhere")
				for n := 1; n <= 99; n++ {
					f.h.addTab(elsewhere, workforce.LogicalID("hahahaha", long, n), "claude", "idle")
				}
			}, want: workforce.ErrInvalidID,
		},
	}
	listed := skillCodes(t, "- **Jev (A57).**")
	spawn := append(skillCodes(t, "- `team up`: "), skillCodes(t, "- `worker spawn`: ")...)
	assert.ElementsMatch(t, spawn, slices.Collect(maps.Keys(tests)), "one case for each refusal of spawn the skill lists")
	assert.Subset(t, spawn, listed)
	for code, tc := range tests {
		t.Run(code, func(t *testing.T) {
			t.Parallel()
			f, _, j := jevFixture(t, cmp.Or(tc.config, jevOn), jevAnswer(routing.ComplexityDemanding, 0.9, 0.95), nil)
			f.svc.Jev = duringJev{fakeJev: j, during: func() {
				if tc.during != nil {
					tc.during(t, f)
				}
			}}
			if tc.prep != nil {
				tc.prep(t, f)
			}
			req := tc.req
			req.Group, req.Count, req.Task = cmp.Or(req.Group, "coder"), cmp.Or(req.Count, 1), cmp.Or(req.Task, jevTask())
			_, err := f.svc.Spawn(t.Context(), req)
			require.ErrorIs(t, err, tc.want)
			want := 0
			if slices.Contains(listed, code) {
				want = 1
				assert.True(t, strings.HasPrefix(err.Error(), "Jev request sent: "), "%v", err)
			} else {
				assert.True(t, strings.HasPrefix(err.Error(), "no Jev request: "), "%v", err)
			}
			assert.Equal(t, want, len(j.all()), "Jev's asks before %s", code)
		})
	}
}

func TestSpawnPlansBeforeJev(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*testing.T, *fixture){
		"full group": func(_ *testing.T, f *fixture) {
			for i := 1; i <= 3; i++ {
				f.h.addTab(f.ws, workforce.LogicalID("ha", "coder", i), "claude", "working")
			}
		},
		"cap changed during preflight": func(t *testing.T, f *fixture) {
			rewrite(t, f, "slots = 3", "slots = 2")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _, j := jevFixture(t, jevOn, jev.Answer{}, nil)
			f.svc.Preflight = func(context.Context, string) error {
				change(t, f)
				return nil
			}
			_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 3, Task: jevTask()})
			require.ErrorIs(t, err, workforce.ErrSlotCap)
			assert.Empty(t, j.all())
			assert.True(t, strings.HasPrefix(err.Error(), "no Jev request: "), "%v", err)
			assert.Empty(t, f.h.params("tab.create"))
		})
	}
}

func TestSpawnRefusalReportsJevFailure(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no key": {jev.ErrNoKey, "no Jev request"},
		"call wrapping a no-key cancellation cause": {fmt.Errorf("%w: %w", jev.ErrCall, jev.ErrNoKey), "Jev request attempted, delivery unknown"},
		"no reply":        {jev.ErrCall, "Jev request attempted, delivery unknown"},
		"HTTP refusal":    {jev.ErrStatus, "Jev request sent"},
		"malformed reply": {jev.ErrAnswer, "Jev request sent"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _, j := jevFixture(t, jevOn, jev.Answer{}, tc.err)
			f.svc.Jev = duringJev{fakeJev: j, during: func() {
				rewrite(t, f, "slots = 3", "slots = 2")
			}}
			_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 3, Task: jevTask()})
			require.ErrorIs(t, err, workforce.ErrSlotCap)
			assert.Len(t, j.all(), 1)
			assert.True(t, strings.HasPrefix(err.Error(), tc.want+": "), "%v", err)
			assert.NotContains(t, err.Error(), jevTask().WorkerAssignment)
			assert.Empty(t, f.h.params("tab.create"))
		})
	}
}

func TestSpawnFailedLoadBeforeJev(t *testing.T) {
	t.Parallel()
	f, _, j := jevFixture(t, jevOn, jev.Answer{}, nil)
	f.svc.Preflight = func(context.Context, string) error {
		rewrite(t, f, "schema_version = 1", "schema_version = [")
		return nil
	}
	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1, Task: jevTask()})
	require.ErrorIs(t, err, workforce.ErrConfig)
	assert.Empty(t, j.all())
	assert.True(t, strings.HasPrefix(err.Error(), "no Jev request: "), "%v", err)
	assert.Empty(t, f.h.params("tab.create"))
}

func TestSkillJevRefusalWithoutTeamChange(t *testing.T) {
	t.Parallel()
	config := jevOn + `
[routing.bindings.claude_strong]
model_id = "gpt-6"
`
	f, _, j := jevFixture(t, config, jevAnswer(routing.ComplexityDemanding, 0.9, 0.95), nil)
	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1, Task: jevTask()})
	require.ErrorIs(t, err, workforce.ErrConfig)
	require.Len(t, j.all(), 1)
	assert.True(t, strings.HasPrefix(err.Error(), "Jev request sent: "), "%v", err)
	assert.Empty(t, f.h.params("tab.create"))

	page, err := skills.FS.ReadFile("herdr-workforce/SKILL.md")
	require.NoError(t, err)
	_, item, ok := strings.Cut(string(page), "- **Jev (A57).**")
	require.True(t, ok)
	item, _, _ = strings.Cut(item, "\n- ")
	assert.NotContains(t, item, "if the team changes")
	assert.Contains(t, item, "Sending does not prove billing")
	assert.Contains(t, item, "no answer")
}

// Jev can fail, so the default must launch even if a demanding answer
// would have selected a valid stronger binding.
func TestSpawnRequiresLaunchableDefaultBeforeJev(t *testing.T) {
	t.Parallel()
	config := jevOn + `
[routing.bindings.claude_mid]
model_id = "gpt-6"
`
	f, _, j := jevFixture(t, config, jevAnswer(routing.ComplexityDemanding, 0.9, 0.95), nil)
	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1, Task: jevTask()})
	assert.Empty(t, j.all())
	assert.Empty(t, f.h.params("tab.create"))
	require.ErrorIs(t, err, workforce.ErrConfig)
	assert.True(t, strings.HasPrefix(err.Error(), "no Jev request: "), "%v", err)
	assert.ErrorContains(t, err, "agent model is a codex model")
}
