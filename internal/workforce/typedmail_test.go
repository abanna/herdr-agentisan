package workforce_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// typedMail is the warning of a boss whose typed mail can answer a form.
const typedMail = "a message typed to ha-boss can answer its open question form. Run herdr-agentisan team check --project herdr-agentisan"

// routeTo makes the daemon's route for the fixture's project the given one;
// the daemon has none for another key.
func (f *fixture) routeTo(boss, mode, provider string) {
	f.svc.BossRoute = func(project string) (string, string, string) {
		if project != "herdr-agentisan" {
			return "", "", ""
		}
		return boss, mode, provider
	}
}

// upAndSpawn is the warnings of a team up, then of a worker spawn, neither
// of which may fail.
func upAndSpawn(t *testing.T, f *fixture) map[string][]string {
	t.Helper()
	up, err := f.svc.Up(t.Context(), workforce.UpRequest{})
	require.NoError(t, err)
	spawned, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	return map[string][]string{"up": up.Warnings, "spawn": spawned.Warnings}
}

// TestUpAndSpawnWarnOnceOfTypedMailToAClaudeBoss (#361): both name the boss,
// what typed mail can do and team check, once, and still do their work.
func TestUpAndSpawnWarnOnceOfTypedMailToAClaudeBoss(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.routeTo("ha-boss", "typed", "claude")
	for op, got := range upAndSpawn(t, f) {
		assert.Equal(t, []string{typedMail}, got, op)
	}
}

// TestUpAndSpawnSayNothingOfOtherMail (#361): only mail typed at this team's
// own boss, last seen as Claude, is warned of.
func TestUpAndSpawnSayNothingOfOtherMail(t *testing.T) {
	t.Parallel()
	for name, route := range map[string][3]string{
		"board":           {"ha-boss", "board", "claude"},
		"held":            {"ha-boss", "held", ""},
		"held for claude": {"ha-boss", "held", "claude"},
		"codex":           {"ha-boss", "typed", "codex"},
		"agent not seen":  {"ha-boss", "typed", ""},
		"another boss":    {"hb-boss", "typed", "claude"},
		"no boss":         {"", "typed", "claude"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.routeTo(route[0], route[1], route[2])
			for op, got := range upAndSpawn(t, f) {
				assert.Empty(t, got, op)
			}
		})
	}
	t.Run("no route", func(t *testing.T) {
		t.Parallel()
		for op, got := range upAndSpawn(t, newFixture(t, teamConfig)) {
			assert.Empty(t, got, op)
		}
	})
}

// TestTypedMailAndTheUnnamedBossAreBothWarnedOf (#361): neither warning
// hides the other.
func TestTypedMailAndTheUnnamedBossAreBothWarnedOf(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.routeTo("ha-boss", "typed", "claude")
	f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
	for op, got := range upAndSpawn(t, f) {
		require.Len(t, got, 2, op)
		assert.True(t, strings.HasPrefix(got[0], "ha-boss has no agent name"), "%s: %q", op, got[0])
		assert.Equal(t, typedMail, got[1], op)
	}
}

// TestStatusAndSendSayNothingOfTypedMail (#361): only up and spawn warn.
func TestStatusAndSendSayNothingOfTypedMail(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.routeTo("ha-boss", "typed", "claude")
	spawned, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	require.True(t, slices.Contains(spawned.Warnings, typedMail), "the same team is warned at spawn")
	status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	sent, err := f.svc.Send(t.Context(), workforce.SendRequest{To: "boss", Body: "one", CallerPane: spawned.Workers[0].PaneID})
	require.NoError(t, err)
	for op, res := range map[string]any{"status": status, "send": sent} {
		_, has := warningsOf(t, res)
		assert.False(t, has, op)
	}
}

// TestUpAndSpawnReadTheRouteOnceTheWorkersStarted (#361): the poll can see
// the boss, or another agent in its pane, while the workers start. Both
// commands judge the route as it is when they answer.
func TestUpAndSpawnReadTheRouteOnceTheWorkersStarted(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before, after string
		want          []string
	}{
		"unseen, then claude": {"", "claude", []string{typedMail}},
		"codex, then claude":  {"codex", "claude", []string{typedMail}},
		"claude, then codex":  {"claude", "codex", nil},
	} {
		for op, run := range map[string]func(*testing.T, *fixture) []string{
			"up": func(t *testing.T, f *fixture) []string {
				t.Helper()
				res, err := f.svc.Up(t.Context(), workforce.UpRequest{})
				require.NoError(t, err)
				return res.Warnings
			},
			"spawn": func(t *testing.T, f *fixture) []string {
				t.Helper()
				res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
				require.NoError(t, err)
				return res.Warnings
			},
		} {
			t.Run(op+" "+name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t, teamConfig)
				f.svc.BossRoute = func(string) (string, string, string) {
					if slices.Contains(f.h.methods(), "agent.start") {
						return "ha-boss", "typed", tc.after
					}
					return "ha-boss", "typed", tc.before
				}
				assert.Equal(t, tc.want, run(t, f))
			})
		}
	}
}

// TestUpAndSpawnAskForTheirOwnProjectsRoute (#361): the route is looked up
// by the project's name, not its short code or another team's key.
func TestUpAndSpawnAskForTheirOwnProjectsRoute(t *testing.T) {
	t.Parallel()
	for own, want := range map[string][]string{"claude": {typedMail}, "codex": nil} {
		t.Run(own, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			other := map[string]string{"claude": "codex", "codex": "claude"}[own]
			f.svc.BossRoute = func(project string) (string, string, string) {
				if project == "herdr-agentisan" {
					return "ha-boss", "typed", own
				}
				return "ha-boss", "typed", other
			}
			for op, got := range upAndSpawn(t, f) {
				assert.Equal(t, want, got, op)
			}
		})
	}
}

// TestTypedMailWarningPromisesNoFix (#361, A74): a boss name two teams share
// stays typed whatever is set, so the warning ends at the command.
func TestTypedMailWarningPromisesNoFix(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.routeTo("ha-boss", "typed", "claude")
	for op, got := range upAndSpawn(t, f) {
		require.Len(t, got, 1, op)
		assert.True(t, strings.HasSuffix(got[0], "Run herdr-agentisan team check --project herdr-agentisan"), "%s: %q", op, got[0])
	}
}
