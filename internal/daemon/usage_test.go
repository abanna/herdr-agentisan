package daemon_test

import (
	"encoding/json"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// TestTeamPollServesTheBossUsage (#280): the usage token on the boss's pane
// comes out of the snapshot op, read back with the dashboard's own strict
// decode, which refuses a key its list does not hold.
func TestTeamPollServesTheBossUsage(t *testing.T) {
	t.Parallel()
	servesBossUsage(t, "high on 23@1738425600 -", `{"effort":"high","fast":true,"five_hour":{"used":23,"resets_at":"2025-02-01T16:00:00Z"}}`)
}

// TestTeamPollServesPastABadReset (#280): a reset time in milliseconds
// already on the boss's pane costs its own window, not the team's snapshot.
func TestTeamPollServesPastABadReset(t *testing.T) {
	t.Parallel()
	servesBossUsage(t, "high on 23@1798000000000 41@1738857600", `{"effort":"high","fast":true,"seven_day":{"used":41,"resets_at":"2025-02-06T16:00:00Z"}}`)
}

// servesBossUsage polls a team whose boss's pane has the usage token and
// waits for a snapshot whose boss has the usage want.
func servesBossUsage(t *testing.T, token, want string) {
	t.Helper()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", liveShort+"-boss"))
	th.setPane("wJ:p1", "agent", "claude")
	th.setToken("wJ:p1", "model", "claude-opus-5-5")
	th.setToken("wJ:p1", "model_at", "4000000000000")
	th.setToken("wJ:p1", "usage", token)
	var logs lockedLog
	dir := shortDir(t)
	o := teamOpts(t, dir, th, noticesConfig(t, "gap = 0\n"))
	ctxRun(t, o, &logs)
	waitLine(t, &logs, "the daemon started")
	served(t, socketPath(t, dir, th.path), func(s snapshot.Snapshot) bool {
		raw, err := json.Marshal(s.Boss)
		require.NoError(t, err)
		var boss struct {
			Usage json.RawMessage `json:"usage"`
		}
		require.NoError(t, json.Unmarshal(raw, &boss))
		return string(boss.Usage) == want
	})
}

// reportLimits gives a pane the model and usage from one statusline report.
func reportLimits(th *teamHerdr, pane, token string) {
	th.setToken(pane, "model", "claude-opus-5-5")
	th.setToken(pane, "model_at", "4000000000000")
	th.setToken(pane, "usage", token)
}

func TestBossUsageWindows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		first, second string
		before, after int
	}{
		{"threshold", "- - 94@4000005000 94@4000005000", "- - 95@4000005000 -", 0, 1},
		{"second reading", "- - - 95@4000005000", "- - - 100@4000005000", 1, 1},
		{"next window", "- - 99@4000005000 -", "- - 95@4000023000 -", 1, 2},
		{"both at once", "", "- - 95@4000005000 98@4000005000", 0, 2},
		{"already reset", "- - 100@4000000000 99@3999999999", "- - - 95@4000005000", 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th := newTeamHerdr(t)
			th.setAgents(named("wJ:p1", "ag-boss"))
			reportLimits(th, "wJ:p1", tc.first)
			o := teamOpts(t, shortDir(t), th, liveConfig(t, ""))
			now := &clock{now: time.Unix(4000000000, 0)}
			o.Now = now.Now
			ctxRun(t, o, &lockedLog{})
			polled(t, th.srv, 3)
			require.Len(t, toasts(t, th), tc.before)
			if tc.name == "next window" {
				now.advance(5 * time.Hour)
			}
			th.setToken("wJ:p1", "usage", tc.second)
			polled(t, th.srv, 3)
			got := toasts(t, th)
			require.Len(t, got, tc.after)
			if tc.name == "both at once" {
				var titles []string
				for _, n := range got {
					require.Equal(t, "request", n.Sound)
					require.Contains(t, n.Body, time.Unix(4000005000, 0).Local().Format("Mon 15:04 MST"))
					titles = append(titles, n.Title)
				}
				require.ElementsMatch(t, []string{
					"agentisan: ag-boss reports 95% of the 5h Claude limit used",
					"agentisan: ag-boss reports 98% of the 7d Claude limit used",
				}, titles)
			}
		})
	}
}

func TestBossUsageSharedWindow(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	withTeam(th)
	th.setAgents(named("wJ:p1", "ag-boss"), named("w14:p1", "ha-boss"))
	const original = "- - 98@4000005000 -"
	reportLimits(th, "wJ:p1", original)
	reportLimits(th, "w14:p1", original)
	cfg := liveConfig(t, "[projects.ha]\nrepo = \"/y\"\nshort = \"ha\"\nlayout = \"tabs\"\n")
	ctxRun(t, teamOpts(t, shortDir(t), th, cfg), &lockedLog{})
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 1)
	// One boss's reset moves while the other keeps reporting the old one.
	th.setToken("w14:p1", "usage", "- - 96@4000005100 -")
	polled(t, th.srv, 3)
	got := toasts(t, th)
	require.Len(t, got, 2)
	require.Contains(t, got[1].Title, "ha-boss")
	th.setToken("wJ:p1", "usage", "")
	th.setToken("w14:p1", "usage", "- - 90@4000005000 -")
	polled(t, th.srv, 2)
	th.setToken("w14:p1", "usage", original)
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 2)
}

func TestBossUsageShiftAndRestart(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setPane("wN:p1", "tab_id", liveWorkspace+":tB")
	th.setAgents(named("wJ:p1", "ag-boss"), named("wN:p1", "incoming"))
	for _, id := range []string{"wJ:p1", "wN:p1"} {
		reportLimits(th, id, "- - - 97@4000005000")
	}
	o := teamOpts(t, shortDir(t), th, liveConfig(t, ""))
	r, _ := ctxRun(t, o, &lockedLog{})
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 1)
	th.setAgents(named("wJ:p1", "outgoing"), named("wN:p1", "ag-boss"))
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 1)
	stop(t, r)
	ctxRun(t, restarted(o), &lockedLog{})
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 2)
}

func TestBossUsageOnlyCurrentNamedClaude(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	dir := shortDir(t)
	bindWorker(t, dir, th, "ag-coder-1", "wN:p1")
	th.setPane("wN:p1", "tab_id", liveWorkspace+":tB")
	th.setAgents(named("wN:p1", "ag-boss"), named("wN:p2", "worker"))
	for _, id := range []string{"wJ:p1", "wN:p1", "wN:p2"} {
		reportLimits(th, id, "- - 96@4000005000 -")
	}
	ctxRun(t, teamOpts(t, dir, th, liveConfig(t, "")), &lockedLog{})
	polled(t, th.srv, 3)
	require.Empty(t, toasts(t, th), "unnamed pane, worker and bound worker in boss tab")
	th.setPane("wJ:p1", "agent", "codex")
	// Let a whole poll see Codex before naming the boss. Otherwise an
	// in-flight poll can pair the old Claude pane with the new name.
	polled(t, th.srv, 2)
	th.setAgents(named("wJ:p1", "ag-boss"))
	polled(t, th.srv, 3)
	require.Empty(t, toasts(t, th), "Codex with leftover tokens")
	th.setPane("wJ:p1", "agent", "claude")
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 1)
}

func TestBossUsageStaleReport(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", "ag-boss"))
	th.setProcs("wJ:p1", agentProc(1002, "claude"))
	reportLimits(th, "wJ:p1", "- - 99@4000005000 -")
	th.setToken("wJ:p1", "model_at", report.FormatModelAt(boot.Add(time.Second)))
	o := teamOpts(t, shortDir(t), th, liveConfig(t, ""))
	o.Hooks.StartTime = (&procs{start: map[int]uint64{os.Getpid(): 77, 1002: 1002}}).startTime
	ctxRun(t, o, &lockedLog{})
	polled(t, th.srv, 3)
	require.Empty(t, toasts(t, th))
	th.setToken("wJ:p1", "model_at", report.FormatModelAt(boot.Add(time.Minute)))
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 1)
}

func TestBossUsageFailedToast(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", "ag-boss"))
	reportLimits(th, "wJ:p1", "- - 100@4000005000 -")
	th.toast = func(herdrtest.Request) herdrtest.Reply {
		return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "server_unavailable", Message: "busy"}}
	}
	var logs lockedLog
	ctxRun(t, teamOpts(t, shortDir(t), th, liveConfig(t, "")), &logs)
	polled(t, th.srv, 4)
	require.Len(t, toasts(t, th), 1)
	require.Contains(t, logs.String(), "the usage toast")
}

// holdUsage blocks only usage replies. Count starts without waiting for
// herdrtest to settle, so the test can check progress during the call.
func holdUsage(th *teamHerdr, release <-chan struct{}) *atomic.Int32 {
	var calls atomic.Int32
	th.toast = func(r herdrtest.Request) herdrtest.Reply {
		var n herdr.Notification
		if json.Unmarshal(r.Params, &n) == nil && strings.Contains(n.Title, "Claude limit") {
			calls.Add(1)
			<-release
		}
		return herdrtest.Reply{Result: map[string]any{"type": "notification_show", "shown": true}}
	}
	return &calls
}

// TestBossUsageSwitchKeepsBoardRoute sends during the first high poll
// after Codex leaves. A prompt is irreversible even if the next poll posts.
func TestBossUsageSwitchKeepsBoardRoute(t *testing.T) {
	t.Parallel()
	th, p, dir := haTeam(t)
	st := stateStore(t, dir, th)
	th.setPane("w14:p1", "agent", "codex")
	release := make(chan struct{})
	defer close(release)
	calls := holdUsage(th, release)
	o := teamOpts(t, dir, th, boardConfig(t))
	o.Poll = 3 * time.Second
	ctxRun(t, o, &lockedLog{})
	sock := socketPath(t, dir, th.path)
	require.Eventually(t, func() bool {
		s, err := daemon.SnapshotOf(t.Context(), sock, daemon.Selector{Project: "ha"})
		return err == nil && s.Boss != nil
	}, ready, 10*time.Millisecond)
	reportLimits(th, "w14:p1", "- - 95@4000000500 95@4000000500")
	th.setPane("w14:p1", "agent", "claude")
	require.Eventually(t, func() bool { return calls.Load() > 0 }, 2*o.Poll, 10*time.Millisecond)
	time.Sleep(500 * time.Millisecond)
	data, err := daemon.Workforce(t.Context(), sock, daemon.OpSend, workforce.SendRequest{
		To: "boss", Body: "during switch", CallerPane: "w14:p2",
	})
	require.NoError(t, err)
	var res workforce.SendResult
	require.NoError(t, json.Unmarshal(data, &res))
	eventuallyState(t, st, res.ID, store.MessageDelivered)
	require.Empty(t, p.to("w14:p1"))
	posts := boardOf(t, st, "ha")
	require.Len(t, posts, 1)
	require.Equal(t, "during switch", posts[0].Body)
}

func TestBossUsageDefersWorkerRekey(t *testing.T) {
	t.Parallel()
	th, _, dir := haTeam(t)
	th.setPane("w14:p2", "tab_id", "w14:t1")
	th.setAgents(named("w14:p2", "ha-boss"))
	th.setShell("w14:p2", 4242, false)
	o := teamOpts(t, dir, th, boardConfig(t))
	o.Hooks.StartTime = (&procs{start: map[int]uint64{os.Getpid(): 77, 4242: 9}}).startTime
	ctxRun(t, o, &lockedLog{})
	polled(t, th.srv, 3)
	require.EqualValues(t, 4242, row(t, dir, th, "ha-coder-1").ShellPID)
	const sample = "- - 98@4000000500 -"
	reportLimits(th, "w14:p2", sample)
	th.setShell("w14:p2", 4242, true)
	th.setPane("w14:p2", "terminal_id", "renewed")
	polled(t, th.srv, 3)
	require.Equal(t, "term_w14:p2", row(t, dir, th, "ha-coder-1").Terminal)
	require.Empty(t, toasts(t, th), "no claim before the terminal is proven")
	th.setShell("w14:p2", 4242, false)
	polled(t, th.srv, 3)
	require.Equal(t, "renewed", row(t, dir, th, "ha-coder-1").Terminal)
	require.Empty(t, toasts(t, th))
	th.setAgents(named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
	reportLimits(th, "w14:p1", sample)
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 1, "the real boss still gets its warning")
}

// Four blocked calls must leave both this poll and following polls free.
// Repeated polls before the replies also prove the claims precede the calls.
func TestBossUsageSlowToastsLeaveBothTeamsRunning(t *testing.T) {
	t.Parallel()
	th, p, dir := haTeam(t)
	th.setAgents(named("wJ:p1", "ag-boss"), named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
	st := stateStore(t, dir, th)
	mail := sent(t, st, coder, haBoss, "worker mail")
	post := sent(t, st, haBoss, coder, "board post")
	cfg := haConfig(t, liveTOML+quietNotices+"[projects.ha.notices]\ndelivery = \"board\"\ngap = 0\n")
	th.setToken("w14:p1", "ctx", "80")
	reportLimits(th, "w14:p1", "- - 95@4000000500 98@4000000500")
	reportLimits(th, "wJ:p1", "- - 95@4000000501 98@4000000501")
	release := make(chan struct{})
	defer close(release)
	calls := holdUsage(th, release)
	_, rec := ctxRun(t, teamOpts(t, dir, th, cfg), &lockedLog{})
	require.Eventually(t, func() bool { return calls.Load() > 0 }, ready, 5*time.Millisecond)
	before := lists(th.srv)
	require.Eventually(t, func() bool {
		return lists(th.srv) >= before+3 && calls.Load() >= 4 &&
			stateOf(t, st, mail.ID).State == store.MessageDelivered &&
			stateOf(t, st, post.ID).State == store.MessageDelivered
	}, 800*time.Millisecond, 10*time.Millisecond, "mail and later polls must not wait for a one-second timeout")
	require.EqualValues(t, 4, calls.Load())
	require.Contains(t, p.to("w14:p2")[0].Text, "worker mail")
	require.Empty(t, p.to("w14:p1"))
	var bodies []string
	for _, b := range boardOf(t, st, "ha") {
		bodies = append(bodies, b.Body)
	}
	require.Contains(t, bodies, "board post")
	require.Contains(t, strings.Join(bodies, "\n"), "you are at 80% context (ceiling: 75%): hand off now; the user has been alerted")
	require.Equal(t, []string{"w14:p1 boss ceiling 80 75 true true"}, ctxEvents(rec))
	s, err := daemon.SnapshotOf(t.Context(), socketPath(t, dir, th.path), daemon.Selector{Project: liveProject})
	require.NoError(t, err)
	require.NotNil(t, s.Boss)
	require.NotNil(t, s.Boss.Usage)
	methods := map[string]bool{}
	for _, r := range th.srv.Requests() {
		methods[r.Method] = true
	}
	require.True(t, methods["workspace.report_metadata"])
	require.True(t, methods["pane.report_metadata"])
}

func TestBossUsageForgetsExpiredClaim(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", "ag-boss"))
	reportLimits(th, "wJ:p1", "- - 95@4000000500 -")
	now := &clock{now: time.Unix(4000000000, 0)}
	o := teamOpts(t, shortDir(t), th, liveConfig(t, ""))
	o.Now = now.Now
	ctxRun(t, o, &lockedLog{})
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 1)
	now.advance(500 * time.Second)
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 1)
	// A clock correction makes the old key observable again.
	now.advance(-time.Second)
	polled(t, th.srv, 3)
	require.Len(t, toasts(t, th), 2)
}
