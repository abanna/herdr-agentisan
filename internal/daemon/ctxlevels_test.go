package daemon_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/logging"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/telemetry"
	"github.com/abanna/herdr-agentisan/internal/telemetry/telemetrytest"
)

// toasts are the notification.show params th received, in order.
func toasts(t *testing.T, th *teamHerdr) []herdr.Notification {
	t.Helper()
	th.srv.Settle(t)
	var out []herdr.Notification
	for _, r := range th.srv.Requests() {
		if r.Method == "notification.show" {
			var n herdr.Notification
			require.NoError(t, json.Unmarshal(r.Params, &n))
			out = append(out, n)
		}
	}
	return out
}

// ctxRun runs a daemon with o, its log in logs as daemon.log has it, and
// returns it with its events.
func ctxRun(t *testing.T, o daemon.Options, logs *lockedLog) (*running, *telemetrytest.Recorder) {
	t.Helper()
	logger, err := logging.New(logs, "info", "json")
	require.NoError(t, err)
	o.Logger = logger
	events, rec := telemetrytest.NewEvents()
	o.Team.Events = events
	return run(t, o), rec
}

// ctxEvents are rec's ctx level events, each as its worker, level, ctx,
// alerted and shown.
func ctxEvents(rec *telemetrytest.Recorder) []string {
	var out []string
	for _, e := range rec.Events() {
		if e.Name != telemetry.EventCtxLevel {
			continue
		}
		a := e.Attrs
		out = append(out, strings.Join([]string{
			a["agentisan.worker.id"].(string), a["agentisan.role"].(string), a["agentisan.ctx.level"].(string),
			jsonOf(a["agentisan.ctx.percent"]), jsonOf(a["agentisan.ctx.threshold"]), jsonOf(a["agentisan.ctx.alerted"]), jsonOf(a["agentisan.ctx.shown"]),
		}, " "))
	}
	return out
}

func jsonOf(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// TestCodexCeilingUsesDisplayScale follows TestTranscriptContextMatchesTheTUI
// across the first displayed 3%, then the 24,610-token sample on the boss.
func TestCodexCeilingUsesDisplayScale(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", liveShort+"-boss"), named("wN:p1", "pee01"))
	for _, id := range []string{"wJ:p1", "wN:p1"} {
		th.setPane(id, "agent", "codex")
		th.setToken(id, "ctx", "2") // 18,160
		th.setToken(id, "ctx_at", "4000000000000")
		th.setToken(id, "ctx_window", "258400")
		th.setToken(id, "ctx_window_at", "4000000000000")
	}
	var logs lockedLog
	cfg := noticesConfig(t, "gap = 0\n[rotation]\ntoken_ceiling = 20000\n")
	_, rec := ctxRun(t, teamOpts(t, shortDir(t), th, cfg), &logs)
	waitLine(t, &logs, "the daemon started")
	assert.Empty(t, toasts(t, th))
	th.setToken("wN:p1", "ctx", "3") // 18,161 through 20,000
	waitLine(t, &logs, "pee01 is at 3% context (ceiling: 3%)")
	th.setToken("wJ:p1", "ctx", "5") // 24,610
	waitLine(t, &logs, "you are at 5% context (ceiling: 3%)")
	assert.Len(t, toasts(t, th), 2)
	assert.Equal(t, []string{
		"wN:p1 worker ceiling 3 3 true true",
		"wJ:p1 boss ceiling 5 3 true true",
	}, ctxEvents(rec))
}

func TestBossAndWorkerWindowCeilings(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", liveShort+"-boss"), named("wN:p1", "pee01"))
	th.setPane("wJ:p1", "agent", "claude")
	th.setPane("wN:p1", "agent", "codex")
	for id, size := range map[string]string{"wJ:p1": "1000000", "wN:p1": "600000"} {
		th.setToken(id, "ctx", "10")
		th.setToken(id, "ctx_at", "4000000000000")
		th.setToken(id, "ctx_window", size)
		th.setToken(id, "ctx_window_at", "4000000000000")
	}
	var logs lockedLog
	cfg := noticesConfig(t, "gap = 0\n[rotation]\ntoken_ceiling = 400000\n")
	_, rec := ctxRun(t, teamOpts(t, shortDir(t), th, cfg), &logs)
	waitLine(t, &logs, "the daemon started")
	th.setToken("wJ:p1", "ctx", "40")
	waitLine(t, &logs, "you are at 40% context (ceiling: 40%): hand off now; the user has been alerted")
	th.setToken("wN:p1", "ctx", "66")
	waitLine(t, &logs, "pee01 is at 66% context (ceiling: 65%): act now; the user has been alerted")
	assert.Len(t, toasts(t, th), 2)
	assert.Equal(t, []string{
		"wJ:p1 boss ceiling 40 40 true true",
		"wN:p1 worker ceiling 66 65 true true",
	}, ctxEvents(rec))
}

// TestCtxLevelsReachTheBoss is A33's notices end to end on herdrtest: a
// worker's ctx crossing each level is told to its boss once, the ceiling
// after a toast that alerts the user, once; the boss is told about its own
// context; a pane in no team is never told about; each crossing is an
// event; and no poll makes a herdr call it did not make before, but the
// toast. The same for a Codex worker and a Codex boss (NERD-5507): a
// Codex's ctx token crosses its levels as a Claude's does.
func TestCtxLevelsReachTheBoss(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"claude", "codex"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			th := newTeamHerdr(t)
			th.setAgents(named("wJ:p1", liveShort+"-boss"), named("wN:p1", "pee01"))
			th.setPane("wJ:p1", "agent", kind)
			th.setPane("wN:p1", "agent", kind)
			th.setToken("w2:p1", "ctx", "90")
			var logs lockedLog
			_, rec := ctxRun(t, teamOpts(t, shortDir(t), th, noticesConfig(t, "gap = 0\n")), &logs)

			waitLine(t, &logs, "the daemon started")
			th.setToken("wN:p1", "ctx", "56")
			waitLine(t, &logs, "pee01 is at 56% context (soft: 55%): let it finish its unit, then rotate it")
			th.setToken("wN:p1", "ctx", "66")
			waitLine(t, &logs, "pee01 is at 66% context (hard: 65%): rotate it now")
			assert.Empty(t, toasts(t, th), "only the ceiling alerts the user")
			before := methodsOf(t, th)
			th.setToken("wN:p1", "ctx", "76")
			waitLine(t, &logs, "pee01 is at 76% context (ceiling: 75%): act now; the user has been alerted")
			th.setToken("wJ:p1", "ctx", "80")
			waitLine(t, &logs, "you are at 80% context (ceiling: 75%): hand off now; the user has been alerted")
			polled(t, th.srv, 3)

			lines := slices.DeleteFunc(noticeLines(&logs), func(l string) bool { return !strings.Contains(l, "context") })
			assert.Equal(t, []string{
				"pee01 is at 56% context (soft: 55%): let it finish its unit, then rotate it",
				"pee01 is at 66% context (hard: 65%): rotate it now",
				"pee01 is at 76% context (ceiling: 75%): act now; the user has been alerted",
				"you are at 80% context (ceiling: 75%): hand off now; the user has been alerted",
			}, lines, "each once; w2:p1, in no team, never")
			assert.Equal(t, []herdr.Notification{
				{Title: "agentisan: pee01 at 76% context", Body: "past the 75% ceiling; its boss is told to rotate it", Sound: "request"},
				{Title: "agentisan: ag-boss at 80% context", Body: "the boss is past the 75% ceiling and is told to hand off", Sound: "request"},
			}, toasts(t, th), "one toast per ceiling crossed")
			assert.Equal(t, []string{
				"wN:p1 worker soft 56 55 false false",
				"wN:p1 worker hard 66 65 false false",
				"wN:p1 worker ceiling 76 75 true true",
				"wJ:p1 boss ceiling 80 75 true true",
			}, ctxEvents(rec))

			after := methodsOf(t, th)
			for m := range before {
				delete(after, m)
			}
			assert.Equal(t, map[string]bool{"notification.show": true}, after, "the ceilings add the toast, and no other method the poll did not call before")
		})
	}
}

// methodsOf is every method th has been asked so far.
func methodsOf(t *testing.T, th *teamHerdr) map[string]bool {
	t.Helper()
	th.srv.Settle(t)
	out := map[string]bool{}
	for _, r := range th.srv.Requests() {
		out[r.Method] = true
	}
	return out
}

// TestCtxCeilingToastNotShown: a toast herdr does not show, a call that
// fails, and one herdr answers past A33's one second are each logged and
// never asked again, and the boss's line says the user was not alerted.
func TestCtxCeilingToastNotShown(t *testing.T) {
	t.Parallel()
	for name, toast := range map[string]herdrtest.Handler{
		"not shown": func(herdrtest.Request) herdrtest.Reply {
			return herdrtest.Reply{Result: map[string]any{"type": "notification_show", "shown": false, "reason": "no_foreground_client"}}
		},
		"refused": func(herdrtest.Request) herdrtest.Reply {
			return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "server_unavailable", Message: "busy"}}
		},
		// A fixed 1.3 s, not a multiple of ToastBudget, so the budget itself
		// is held to A33's "within one second".
		"past one second": func(herdrtest.Request) herdrtest.Reply {
			time.Sleep(1300 * time.Millisecond)
			return herdrtest.Reply{Result: map[string]any{"type": "notification_show", "shown": true, "reason": ""}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			th := newTeamHerdr(t)
			th.setAgents(named("wN:p1", "pee01"))
			th.toast = toast
			var logs lockedLog
			_, rec := ctxRun(t, teamOpts(t, shortDir(t), th, noticesConfig(t, "gap = 0\n")), &logs)

			waitLine(t, &logs, "the daemon started")
			th.setToken("wN:p1", "ctx", "90")
			waitLine(t, &logs, "pee01 is at 90% context (ceiling: 75%): act now; the user's alert was not shown")
			polled(t, th.srv, 3)
			assert.Len(t, toasts(t, th), 1, "never asked again")
			assert.Contains(t, logs.String(), "the context ceiling's toast")
			assert.Equal(t, []string{"wN:p1 worker ceiling 90 75 true false"}, ctxEvents(rec))
		})
	}
}

// TestCtxThresholdsFromTheRepoFile: a group's thresholds come from its
// project's repo file, read when the daemon starts (A46, A33), and a repo
// file that cannot be read is logged and leaves its project the thresholds
// of its other layers.
func TestCtxThresholdsFromTheRepoFile(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		repoFile, want string
	}{
		"its group's":                       {"[groups.coder]\nworkers = 1\nslots = 2\nrotation = { thresholds = [20, 40, 60] }\n", "pee01 is at 40% context (hard: 40%): rotate it now"},
		"not read":                          {"verify = [[\"x\"]]\n", "pee01 is at 40% context (soft: 35%): let it finish its unit, then rotate it"},
		"the project's, from the repo file": {"[rotation]\nthresholds = [30, 35, 38]\n", "pee01 is at 40% context (ceiling: 38%): act now; the user has been alerted"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			repo, cfg := t.TempDir(), t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(repo, settings.RepoFileName), []byte("schema_version = 1\n"+tc.repoFile), 0o600))
			body := "schema_version = 1\n[notices]\ngap = 0\n[projects.agentisan]\nrepo = \"" + repo + "\"\nshort = \"ag\"\nlayout = \"tabs\"\n[projects.agentisan.rotation]\nthresholds = [35, 50, 70]\n"
			require.NoError(t, os.WriteFile(filepath.Join(cfg, settings.FileName), []byte(body), 0o600))
			th := newTeamHerdr(t)
			th.setAgents(named("wN:p1", "pee01"))
			var logs lockedLog
			ctxRun(t, teamOpts(t, shortDir(t), th, cfg), &logs)

			waitLine(t, &logs, tc.want)
			if name == "not read" {
				assert.Contains(t, logs.String(), "the project's repo file is not read")
				assert.Contains(t, logs.String(), "verify")
			}
		})
	}
}

// TestCtxLevelsAfterARestart: a restarted daemon remembers no level, so it
// tells the boss once more about a worker past one.
func TestCtxLevelsAfterARestart(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wN:p1", "pee01"))
	th.setToken("wN:p1", "ctx", "70")
	dir, cfg := shortDir(t), noticesConfig(t, "gap = 0\n")
	const line = "pee01 is at 70% context (hard: 65%): rotate it now"

	var before lockedLog
	first, _ := ctxRun(t, teamOpts(t, dir, th, cfg), &before)
	assert.Equal(t, 1, waitLine(t, &before, line))
	polled(t, th.srv, 2)
	first.cancel()
	require.NoError(t, first.wait(t, ready))
	assert.Equal(t, 1, waitLine(t, &before, line), "once while it ran")

	var after lockedLog
	ctxRun(t, restarted(teamOpts(t, dir, th, cfg)), &after)
	assert.Equal(t, 1, waitLine(t, &after, line), "once more after the restart")
}

// TestCtxWatchIgnoresACodexCtxLeftBehind is A27 at the boss's end
// (NERD-5507): nothing clears a Codex's ctx when it exits, so a pane
// agent.list still names but herdr detects no agent in, holding the 70% the
// Codex left, crosses no level and shows "ctx  --". Once herdr detects a
// Codex there again, its ctx is a level.
func TestCtxWatchIgnoresACodexCtxLeftBehind(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", liveShort+"-boss"), named("wN:p1", "pee01"))
	th.setPane("wN:p1", "agent", nil)
	th.setToken("wN:p1", "ctx", "70")
	var logs lockedLog
	_, rec := ctxRun(t, teamOpts(t, shortDir(t), th, noticesConfig(t, "gap = 0\n")), &logs)

	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 3)
	assert.Empty(t, ctxEvents(rec), "the ctx a Codex left behind is no level")
	assert.Equal(t, map[string]string{"ctx_ok": "ctx  --", "ctx_warn": "", "ctx_hot": ""}, lastBands(t, th, "wN:p1"))

	th.setPane("wN:p1", "agent", "codex")
	waitLine(t, &logs, "pee01 is at 70% context (hard: 65%): rotate it now")
	assert.Equal(t, []string{"wN:p1 worker hard 70 65 false false"}, ctxEvents(rec))
}

// TestCtxWatchACodexWithNoHooksTellsNothing (NERD-5507): a Codex whose ctx
// hooks are not installed (A22) writes no ctx token, so it crosses no level
// and shows "ctx  --". The first ctx it writes is a level.
func TestCtxWatchACodexWithNoHooksTellsNothing(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", liveShort+"-boss"), named("wN:p1", "pee01"))
	th.setPane("wN:p1", "agent", "codex")
	th.setToken("wN:p1", "ctx", "") // liveTabs gives it 40
	var logs lockedLog
	_, rec := ctxRun(t, teamOpts(t, shortDir(t), th, noticesConfig(t, "gap = 0\n")), &logs)

	waitLine(t, &logs, "the daemon started")
	polled(t, th.srv, 3)
	assert.Empty(t, ctxEvents(rec), "no ctx, no level")
	assert.Equal(t, map[string]string{"ctx_ok": "ctx  --", "ctx_warn": "", "ctx_hot": ""}, lastBands(t, th, "wN:p1"))

	th.setToken("wN:p1", "ctx", "70")
	waitLine(t, &logs, "pee01 is at 70% context (hard: 65%): rotate it now")
	assert.Equal(t, []string{"wN:p1 worker hard 70 65 false false"}, ctxEvents(rec))
}
