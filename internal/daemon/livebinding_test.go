package daemon_test

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// liveBoss is team ha on the real daemon, with ha-coder-1 in w14:p2 to send,
// w14:p1 in the boss's tab and a second pane, w14:p3, there too. The test's
// own process runs in w14:p1, so a board op it sends comes from that pane.
type liveBoss struct {
	th   *teamHerdr
	pr   *prompter
	dir  string
	sock string
}

func newLiveBoss(t *testing.T, board bool, agent string, names ...map[string]any) *liveBoss {
	t.Helper()
	th := newTeamHerdr(t)
	withTeam(th)
	th.mu.Lock()
	th.panes = append(th.panes, map[string]any{"pane_id": "w14:p3", "terminal_id": "term_w14:p3", "workspace_id": "w14", "tab_id": "w14:t1", "agent": "claude", "agent_status": "idle"})
	th.mu.Unlock()
	th.setPane("w14:p1", "agent", agent)
	th.setShell("w14:p1", uint32(os.Getpid()), false) //nolint:gosec // G115: a pid fits
	th.setAgents(names...)
	lb := &liveBoss{th: th, pr: newPrompter(th), dir: shortDir(t)}
	seedRow(t, lb.dir, th, "ha-coder-1", "w14:p2", "term_w14:p2", 0, 0)
	cfg := "[projects.ha]\nrepo = \"/x\"\nshort = \"ha\"\nlayout = \"tabs\"\n" + quietNotices
	if board {
		cfg += "[projects.ha.notices]\ndelivery = \"board\"\n"
	}
	lb.sock = socketPath(t, lb.dir, th.path)
	serving(t, teamOpts(t, lb.dir, th, configDir(t, cfg)), th.fakeHerdr)
	return lb
}

// bindWorker gives pane to the worker ha-coder-9 by a workers row in status.
func (lb *liveBoss) bindWorker(t *testing.T, pane, status string) {
	t.Helper()
	seedRow(t, lb.dir, lb.th, "ha-coder-9", pane, "term_"+pane, 0, 0)
	execDB(t, lb.dir, lb.th, "UPDATE workers SET status = ? WHERE logical_id = 'ha-coder-9'", status)
	polled(t, lb.th.srv, 2)
}

func (lb *liveBoss) mail(t *testing.T, body string) {
	t.Helper()
	_, err := daemon.Workforce(t.Context(), lb.sock, daemon.OpSend, workforce.SendRequest{To: "boss", Body: body, CallerPane: "w14:p2"})
	require.NoError(t, err)
	polled(t, lb.th.srv, 3)
}

func (lb *liveBoss) posts(t *testing.T) (bodies []string) {
	t.Helper()
	page, err := stateStore(t, lb.dir, lb.th).PeekBoard(t.Context(), "ha", store.ReaderUser, nil, false, 10)
	require.NoError(t, err)
	for _, p := range page.Posts {
		bodies = append(bodies, p.Body)
	}
	return bodies
}

// TestALiveWorkersPaneIsNotTheBoss (#264): a pane a live worker's row binds,
// renamed to the boss's name in the boss's tab, gets no boss mail, typed or
// posted, and cannot read the board. The unbound cases are the known limit:
// there the name still decides.
func TestALiveWorkersPaneIsNotTheBoss(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agent, status string
		board         bool
		typed, posted int
		reads         bool
	}{
		"typed team, Claude worker":          {agent: "claude", status: store.StatusActive},
		"typed team, Codex worker":           {agent: "codex", status: store.StatusActive},
		"typed team, worker still starting":  {agent: "claude", status: store.StatusStarting},
		"board team, Claude worker":          {agent: "claude", status: store.StatusActive, board: true},
		"board team, Codex worker":           {agent: "codex", status: store.StatusActive, board: true},
		"limit: typed team, the row is lost": {agent: "claude", status: store.StatusLost, typed: 1, reads: true},
		"limit: board team, the row is lost": {agent: "claude", status: store.StatusLost, board: true, posted: 1, reads: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lb := newLiveBoss(t, tc.board, tc.agent, named("w14:p1", "ha-coder-9"), named("w14:p2", "ha-coder-1"))
			lb.bindWorker(t, "w14:p1", tc.status)
			lb.th.setAgents(named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
			polled(t, lb.th.srv, 2)
			lb.mail(t, "for the boss")
			assert.Len(t, lb.pr.to("w14:p1"), tc.typed, "typed into the pane")
			assert.Len(t, lb.posts(t), tc.posted, "posted")
			r := readsOnce(t, lb.sock)
			assert.Equal(t, tc.reads, r.OK, "the board, read from the pane")
			if !tc.reads {
				require.NotNil(t, r.Error)
				assert.Equal(t, "not_allowed", r.Error.Code)
			}
		})
	}
}

// TestALiveWorkersAgentIsNotRemembered (#264, A74): once a board team's
// Claude boss was seen, a live Codex worker renamed to the boss's name does
// not turn the delivery to typed: the mail is posted for the boss.
func TestALiveWorkersAgentIsNotRemembered(t *testing.T) {
	t.Parallel()
	lb := newLiveBoss(t, true, "codex", named("w14:p3", "ha-boss"), named("w14:p1", "ha-coder-9"), named("w14:p2", "ha-coder-1"))
	lb.bindWorker(t, "w14:p1", store.StatusActive)
	lb.mail(t, "one")
	require.Equal(t, []string{"one"}, lb.posts(t), "the Claude boss was seen")
	lb.th.setAgents(named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
	polled(t, lb.th.srv, 2)
	lb.mail(t, "two")
	assert.ElementsMatch(t, []string{"one", "two"}, lb.posts(t))
	assert.Empty(t, lb.pr.to("w14:p1"), "typed into the worker's pane")
}

// TestARealBossInALiveWorkersPaneWaits pins #264's accepted cost: nothing
// tells a real boss started in a live worker's pane from that worker
// renamed, so its mail is held and its board refused. Started in a pane of
// its own, it gets the held mail.
func TestARealBossInALiveWorkersPaneWaits(t *testing.T) {
	t.Parallel()
	lb := newLiveBoss(t, false, "claude", named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
	lb.bindWorker(t, "w14:p1", store.StatusActive)
	lb.mail(t, "held")
	assert.Empty(t, lb.pr.all(), "held while the worker's row binds the pane")
	assert.False(t, readsOnce(t, lb.sock).OK, "the board")

	lb.th.setAgents(named("w14:p3", "ha-boss"), named("w14:p2", "ha-coder-1"))
	require.Eventually(t, func() bool { return len(lb.pr.to("w14:p3")) == 1 }, ready, 5*time.Millisecond, "the held mail reaches the boss's own pane")
	assert.Contains(t, lb.pr.to("w14:p3")[0].Text, "held")
	assert.Empty(t, lb.pr.to("w14:p1"))
}

// Hold the first reply across a poll so the same dispatch pass still has
// mail to claim after the boss's name moves to a worker (#264).
func TestBossDrainStopsWhenTheNameMovesToAWorker(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		board bool
	}{
		{"typed", false},
		{"board with a Codex boss", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			boss := named("w14:p1", "ha-boss")
			sender := named("w14:p2", "ha-coder-1")
			lb := newLiveBoss(t, tc.board, "codex", boss, sender)
			lb.bindWorker(t, "w14:p3", store.StatusActive)
			st := stateStore(t, lb.dir, lb.th)
			release := lb.pr.hold(t, haBoss.ID)
			first := sent(t, st, haBoss, coder, "first")
			require.Equal(t, "w14:p1", lb.pr.next(t).Pane)
			second := sent(t, st, haBoss, coder, "second")
			lb.th.setAgents(named("w14:p3", "ha-boss"), sender)
			polled(t, lb.th.srv, 2)
			release()

			eventuallyState(t, st, first.ID, store.MessageDelivered)
			polled(t, lb.th.srv, 2)
			assert.Empty(t, lb.pr.to("w14:p3"))
			assert.Empty(t, lb.posts(t))
			assert.Equal(t, store.MessageQueued, stateOf(t, st, second.ID).State)

			lb.th.setAgents(boss, sender)
			eventuallyState(t, st, second.ID, store.MessageDelivered)
			got := lb.pr.to("w14:p1")
			require.Len(t, got, 2)
			assert.Contains(t, got[1].Text, "second")
		})
	}
}

// A failed pane list leaves no model. A pass already typing must wait just
// like a new pass, even if herdr still answers prompts by name (#264).
func TestBossDrainWaitsWithoutAModel(t *testing.T) {
	t.Parallel()
	boss := named("w14:p1", "ha-boss")
	sender := named("w14:p2", "ha-coder-1")
	lb := newLiveBoss(t, false, "codex", boss, sender)
	lb.bindWorker(t, "w14:p3", store.StatusActive)
	st := stateStore(t, lb.dir, lb.th)
	release := lb.pr.hold(t, haBoss.ID)
	first := sent(t, st, haBoss, coder, "first")
	require.Equal(t, "w14:p1", lb.pr.next(t).Pane)
	second := sent(t, st, haBoss, coder, "second")

	failLists := func(fail bool) {
		lb.th.mu.Lock()
		defer lb.th.mu.Unlock()
		lb.th.panesErr = fail
	}
	paneLists := func() int {
		n := 0
		for _, r := range lb.th.srv.Requests() {
			if r.Method == "pane.list" {
				n++
			}
		}
		return n
	}
	waitLists := func() {
		t.Helper()
		before := paneLists()
		require.Eventually(t, func() bool { return paneLists() >= before+3 }, ready, 5*time.Millisecond)
	}
	failLists(true)
	lb.th.setAgents(named("w14:p3", "ha-boss"), sender)
	waitLists()
	release()
	eventuallyState(t, st, first.ID, store.MessageDelivered)
	waitLists()
	assert.Empty(t, lb.pr.to("w14:p3"))
	assert.Equal(t, store.MessageQueued, stateOf(t, st, second.ID).State)

	lb.th.setAgents(boss, sender)
	failLists(false)
	eventuallyState(t, st, second.ID, store.MessageDelivered)
	got := lb.pr.to("w14:p1")
	require.Len(t, got, 2)
	assert.Contains(t, got[1].Text, "second")
}
