package workforce_test

import (
	"cmp"
	"context"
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
// Jev is asked; every other refusal of spawn the skill lists is reached with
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
		"slot_cap":      {req: workforce.SpawnRequest{Count: 4}, want: workforce.ErrSlotCap},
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
			}
			assert.Equal(t, want, len(j.all()), "Jev's asks before %s", code)
		})
	}
}
