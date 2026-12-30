package daemon_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// TestASessionBesideTheBossIsNotTheBoss (#365): while w14:p3 has the boss's
// name, the Claude beside it is told of no post and reads none, whatever its
// own name, listed or not, agent.list failing or not; once the boss's pane is
// closed and the name is its own, the next Stop tells and its first read is
// answered.
func TestASessionBesideTheBossIsNotTheBoss(t *testing.T) {
	t.Parallel()
	const peek = `{"v":1,"op":"board.peek","args":{"limit":50}}` // asked once: the client would repeat a not_ready
	for name, tc := range map[string]struct {
		beside     []map[string]any
		undetect   bool
		fail       bool
		foreground bool
		argv       []string
	}{
		"named <boss>-next":                   {beside: []map[string]any{named("w14:p1", "ha-boss-next")}},
		"another candidate name":              {beside: []map[string]any{named("w14:p1", "successor")}},
		"listed with no name yet":             {beside: []map[string]any{named("w14:p1", "")}},
		"not listed yet":                      {},
		"no foreground processes":             {undetect: true},
		"listed after pane.list without argv": {undetect: true, beside: []map[string]any{named("w14:p1", "")}, foreground: true},
		"undetected without argv":             {undetect: true, foreground: true},
		"unknown foreground":                  {undetect: true, foreground: true, argv: []string{"wrapper"}},
		"shell":                               {undetect: true, foreground: true, argv: []string{"-zsh"}},
		"shell command, failed list":          {undetect: true, fail: true, foreground: true, argv: []string{"herdr-agentisan", "board", "read"}},
		"Claude started since the poll":       {undetect: true, foreground: true, argv: []string{"/bin/claude"}},
		"agent.list fails":                    {beside: []map[string]any{named("w14:p1", "ha-boss-next")}, fail: true},
		"agent.list fails, with no name":      {fail: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lb := newLiveBoss(t, true, "claude", append(tc.beside, named("w14:p2", "ha-coder-1"), named("w14:p3", "ha-boss"))...)
			if tc.undetect {
				lb.th.setPane("w14:p1", "agent", nil)
			}
			lb.mail(t, "for the boss")
			lb.th.failAgents(tc.fail)
			polled(t, lb.th.srv, 3)
			if tc.foreground {
				lb.th.setProcs("w14:p1", agentProc(os.Getpid(), tc.argv...))
			}
			// A single request distinguishes a final refusal from a retry loop.
			refused := decodeReply(t, askLine(t, lb.sock, `{"v":1,"op":"board.wait","args":{"wake":"beside"}}`))
			require.NotNil(t, refused.Error)
			require.Equal(t, "not_allowed", refused.Error.Code)
			require.NoError(t, daemon.BoardWake(t.Context(), lb.sock, "", payload("beside", "SessionStart"), 10*time.Millisecond))

			for _, ask := range []string{
				peek,
				`{"v":1,"op":"board.read","args":{"all":true}}`,
				`{"v":1,"op":"board.seen","args":{"upto":1}}`,
				`{"v":1,"op":"board.wait","args":{"timeout":100000000}}`,
			} {
				r := decodeReply(t, askLine(t, lb.sock, ask))
				require.NotNil(t, r.Error, "the second session ran %s", ask)
				assert.Equal(t, "not_allowed", r.Error.Code)
				assert.Contains(t, r.Error.Message, `another session holds "ha-boss" in pane "w14:p3"`)
				assert.NotContains(t, r.Error.Message, "\n")
			}

			lb.th.setPane("w14:p1", "agent", "claude")
			lb.closePane("w14:p3")
			lb.th.setAgents(named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
			r := decodeReply(t, askLine(t, lb.sock, peek))
			require.True(t, r.OK, "the new boss's first read: %+v", r.Error)
			assert.Contains(t, string(r.Data), "for the boss")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			require.ErrorIs(t, daemon.BoardWake(ctx, lb.sock, "", payload("beside", "Stop"), 10*time.Millisecond), daemon.ErrPostsWait)
		})
	}
}

// closePane takes pane off herdr's list.
func (lb *liveBoss) closePane(pane string) {
	lb.th.mu.Lock()
	defer lb.th.mu.Unlock()
	lb.th.panes = slices.DeleteFunc(slices.Clone(lb.th.panes), func(p map[string]any) bool { return p["pane_id"] == pane })
}

// besideHerdr is placeHerdr with an agent.get of its own, nil for one that
// fails, and a count of how often it was asked.
type besideHerdr struct {
	herdr.Client
	holder atomic.Pointer[herdr.Agent]
	asked  atomic.Int32
	list   []herdr.AgentInfo
}

func (h *besideHerdr) GetAgent(_ context.Context, name string) (herdr.Agent, error) {
	h.asked.Add(1)
	if a := h.holder.Load(); a != nil && name == a.Name {
		return *a, nil
	}
	return herdr.Agent{}, errors.New("herdr unavailable")
}

func (h *besideHerdr) ListAgents(context.Context) ([]herdr.AgentInfo, error) {
	if h.list == nil {
		return nil, errors.New("list unavailable")
	}
	return h.list, nil
}

// besideTeam is team ha whose last poll saw the boss in w1:pB (pid 101) and
// other in w1:pE (pid 501), and the placement of a pid in it.
func besideTeam(t *testing.T, other team.Worker) (*besideHerdr, func(pid int) (daemon.BoardCaller, error)) {
	t.Helper()
	other.ID, other.Pane.ID, other.Pane.TabID = "w1:pE", "w1:pE", "t1"
	m := &team.Model{PaneTerminals: placeTerminals(), Projects: []team.Project{{Name: "ha", Boss: []team.Worker{
		{ID: "w1:pB", Pane: team.Pane{ID: "w1:pB", TabID: "t1", Name: "ha-boss", Agent: "claude"}},
		other,
		{Bound: true, Pane: team.Pane{ID: "w1:pF", TabID: "t1", Agent: "claude"}},
	}}}}
	h := &besideHerdr{Client: placeHerdr(t, false)}
	place := daemon.PlaceBoardCaller(func() (*team.Model, map[string]string) { return m, map[string]string{"ha": "ha-boss"} }, h, boardStat, 42)
	return h, func(pid int) (daemon.BoardCaller, error) {
		return place(t.Context(), daemon.Peer{Known: true, UID: 42, PID: pid})
	}
}

// TestTheNameDecidesBesideTheBoss (#365): the poll's model still has the old
// names, so only a fresh agent.get can answer; it is asked only when another
// unbound pane shares the boss's place with the caller.
func TestTheNameDecidesBesideTheBoss(t *testing.T) {
	t.Parallel()
	next := team.Worker{Pane: team.Pane{Name: "ha-boss-next", Agent: "claude"}}
	bound := next
	bound.Bound = true
	const boss, other = 101, 501
	for name, tc := range map[string]struct {
		other  team.Worker
		holder string
		pid    int
		want   error
		asked  int32
	}{
		"the boss, a candidate beside it":       {next, "w1:pB", boss, nil, 1},
		"the candidate":                         {next, "w1:pB", other, daemon.ErrNotAllowed, 1},
		"the candidate, renamed since the poll": {next, "w1:pE", other, nil, 1},
		"the old pane after rename":             {next, "w1:pE", boss, daemon.ErrNotAllowed, 1},
		"another team holds the name":           {next, "w2:pB", boss, nil, 1},
		"a worker in the tab holds it":          {next, "w1:pF", boss, nil, 1},
		"boss lookup failed":                    {next, "", boss, daemon.ErrNotReady, 1},
		"candidate lookup failed":               {next, "", other, daemon.ErrNotReady, 1},
		"boss beside a shell, lookup failed":    {team.Worker{}, "", boss, nil, 1},
		"boss beside a shell, lookup works":     {team.Worker{}, "w1:pB", boss, nil, 1},
		"undetected holder beside an agent":     {team.Worker{}, "w1:pE", boss, daemon.ErrNotAllowed, 1},
		"a shell beside the boss":               {team.Worker{}, "w1:pB", other, daemon.ErrNotAllowed, 1},
		"shell lookup failed":                   {team.Worker{}, "", other, daemon.ErrNotReady, 1},
		"a worker's pane is no other boss":      {bound, "", boss, nil, 0},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, place := besideTeam(t, tc.other)
			if tc.holder != "" {
				h.holder.Store(&herdr.Agent{PaneID: tc.holder, Name: "ha-boss"})
			}
			who, err := place(tc.pid)
			require.ErrorIs(t, err, tc.want)
			if tc.want == nil {
				assert.Equal(t, store.ReaderBoss, who.Reader)
			}
			assert.Equal(t, tc.asked, h.asked.Load())
		})
	}
}

// TestBossWaitSurvivesFailedLookup (#365): the wait of the boss that is
// still in charge answers while a candidate is open and agent.get fails.
func TestBossWaitSurvivesFailedLookup(t *testing.T) {
	t.Parallel()
	h, place := besideTeam(t, team.Worker{Pane: team.Pane{Agent: "claude"}})
	h.holder.Store(&herdr.Agent{PaneID: "w1:pB", Name: "ha-boss"})
	r := &wakeRig{t: t, st: boardStore(t), dir: shortDir(t)}
	r.socket, r.stop, r.waiting = daemon.ServeBoard(t, r.dir, r.st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) { return place(101) })
	own := r.own(t.Context(), daemon.BoardWaitRequest{})
	r.inForce(1)
	h.holder.Store(nil)
	boardPost(t, r.st, "ha", "while the lookup fails")
	require.NoError(t, ended(t, own, "the boss's own wait"))
}

// The named boss can still use the board throughout the split, even when the
// poll has no names. The dashboard in that same tab keeps its own read mark.
func TestReadersBesideTheBoss(t *testing.T) {
	t.Parallel()
	lb := newLiveBoss(t, true, "claude", named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
	lb.mail(t, "still here")
	for _, fail := range []bool{false, true} {
		lb.th.failAgents(fail)
		polled(t, lb.th.srv, 2)
		for _, ask := range []string{
			`{"v":1,"op":"board.peek","args":{}}`,
			`{"v":1,"op":"board.wait","args":{}}`,
		} {
			r := decodeReply(t, askLine(t, lb.sock, ask))
			require.True(t, r.OK, "%+v", r.Error)
			assert.Contains(t, string(r.Data), `"reader":"boss"`)
		}
	}
	lb.th.setProcs("w14:p1", agentProc(os.Getpid(), "herdr-agentisan", "dashboard"))
	r := decodeReply(t, askLine(t, lb.sock, `{"v":1,"op":"board.peek","args":{}}`))
	require.True(t, r.OK, "%+v", r.Error)
	assert.Contains(t, string(r.Data), `"reader":"user"`)
}

// A missing name is a successful answer. Neither session loses the board
// while the boss has no name, even if agent.list is unavailable as well.
func TestNoNameBesideTheBoss(t *testing.T) {
	t.Parallel()
	for _, pane := range []string{"w14:p1", "w14:p3"} {
		t.Run(pane, func(t *testing.T) {
			t.Parallel()
			lb := newLiveBoss(t, true, "claude", named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1"))
			lb.mail(t, "waiting")
			lb.th.setAgents(named("w14:p3", "helper"))
			lb.th.failAgents(true)
			lb.th.setShell("w14:p1", 1, false)
			lb.th.setShell(pane, uint32(os.Getpid()), false) //nolint:gosec // G115: a pid fits
			polled(t, lb.th.srv, 2)
			for _, ask := range []string{
				`{"v":1,"op":"board.peek","args":{}}`,
				`{"v":1,"op":"board.wait","args":{}}`,
				`{"v":1,"op":"board.wait","args":{"wake":"helper"}}`,
			} {
				r := decodeReply(t, askLine(t, lb.sock, ask))
				require.True(t, r.OK, "%s: %+v", ask, r.Error)
				assert.Contains(t, string(r.Data), `"reader":"boss"`)
			}
		})
	}
}

// pE is in the boss tab, outside the model's boss place. This covers a split
// before the first poll and the labelled dashboard split running a command.
func TestHookBesideTheBossOutsideTheModel(t *testing.T) {
	t.Parallel()
	m := &team.Model{PaneTerminals: placeTerminals(), Projects: []team.Project{{Name: "ha", Boss: []team.Worker{{Pane: team.Pane{ID: "w1:pB", TabID: "t1", Agent: "claude"}}}}}}
	place := daemon.PlaceBoardCaller(func() (*team.Model, map[string]string) { return m, map[string]string{"ha": "ha-boss"} }, placeHerdr(t, false), boardStat, 42)
	sock, _, _ := daemon.ServeBoard(t, shortDir(t), boardStore(t), func(ctx context.Context, p daemon.Peer) (daemon.BoardCaller, error) {
		p.UID, p.PID, p.Known = 42, 501, true
		return place(ctx, p)
	})
	r := decodeReply(t, askLine(t, sock, `{"v":1,"op":"board.wait","args":{"wake":"early"}}`))
	require.NotNil(t, r.Error)
	require.Equal(t, "not_allowed", r.Error.Code)
}

// A hook rechecks the name before waking. A failed lookup retries, but a
// positive answer for the other pane ends this hook without a wake.
func TestHookBesideTheBossRechecks(t *testing.T) {
	t.Parallel()
	for _, failed := range []bool{true, false} {
		t.Run(map[bool]string{true: "failed lookup", false: "name moved"}[failed], func(t *testing.T) {
			t.Parallel()
			h := &besideHerdr{Client: placeHerdr(t, false)}
			boss := &herdr.Agent{PaneID: "w1:pB", Name: "ha-boss"}
			h.holder.Store(boss)
			m := &team.Model{PaneTerminals: placeTerminals(), Projects: []team.Project{{Name: "ha", Boss: []team.Worker{
				{Pane: team.Pane{ID: "w1:pB", Agent: "claude"}}, {Pane: team.Pane{ID: "w1:pE", Agent: "claude"}},
			}}}}
			place := daemon.PlaceBoardCaller(func() (*team.Model, map[string]string) { return m, map[string]string{"ha": "ha-boss"} }, h, boardStat, 42)
			r := &wakeRig{t: t, st: boardStore(t), dir: shortDir(t)}
			r.socket, r.stop, r.waiting = daemon.ServeBoard(t, r.dir, r.st, func(ctx context.Context, p daemon.Peer) (daemon.BoardCaller, error) {
				p.UID, p.PID, p.Known = 42, 101, true
				return place(ctx, p)
			})
			hook := r.hook(t.Context(), "old", "Stop")
			r.inForce(1)
			if failed {
				h.holder.Store(nil)
			} else {
				h.holder.Store(&herdr.Agent{PaneID: "w1:pE", Name: "ha-boss"})
			}
			boardPost(t, r.st, "ha", "after placement")
			if !failed {
				require.NoError(t, ended(t, hook, "hook still asks after losing the name"))
				return
			}
			require.Eventually(t, func() bool { return h.asked.Load() >= 3 }, 5*time.Second, 10*time.Millisecond)
			silent(t, hook, "a lookup failure must not end the old boss's hook")
			h.holder.Store(boss)
			require.ErrorIs(t, ended(t, hook, "old hook lost"), daemon.ErrPostsWait)
		})
	}
}

// Unlike an ordinary wait, --skip must place the caller again before
// returning a page. A failed lookup leaves its post unread.
func TestSkipBesideTheBossRechecks(t *testing.T) {
	t.Parallel()
	h, place := besideTeam(t, team.Worker{Pane: team.Pane{Agent: "claude"}})
	h.holder.Store(&herdr.Agent{PaneID: "w1:pB", Name: "ha-boss"})
	st := boardStore(t)
	boardPost(t, st, "ha", "waiting")
	_, err := daemon.WaitOn(t.Context(), st, func(context.Context, daemon.Peer) (daemon.BoardCaller, error) {
		who, err := place(101)
		h.holder.Store(nil)
		return who, err
	}, daemon.BoardWaitRequest{Skip: &[]string{"ci_passed"}})
	require.ErrorIs(t, err, daemon.ErrNotReady)
	assert.Equal(t, int32(2), h.asked.Load())
	state, err := st.BoardStatus(t.Context(), "ha", store.ReaderBoss)
	require.NoError(t, err)
	assert.EqualValues(t, 1, state.Unread)
}

// The double fault: herdr detects no agent in the boss's pane AND the poll's
// agent.list failed, while agent.get says the boss holds the name.
func TestProbeBossUnseenInModel(t *testing.T) {
	t.Parallel()
	lb := newLiveBoss(t, true, "claude", named("w14:p1", "ha-boss-next"), named("w14:p2", "ha-coder-1"), named("w14:p3", "ha-boss"))
	lb.mail(t, "for the boss")
	lb.th.setPane("w14:p3", "agent", nil)
	lb.th.failAgents(true)
	polled(t, lb.th.srv, 3)
	for _, line := range []string{
		`{"v":1,"op":"board.peek","args":{}}`,
		`{"v":1,"op":"board.wait","args":{"wake":"next"}}`,
		`{"v":1,"op":"board.wait","args":{}}`,
		`{"v":1,"op":"board.seen","args":{"upto":1}}`,
	} {
		r := decodeReply(t, askLine(t, lb.sock, line))
		if assert.NotNil(t, r.Error, "candidate ran %s: %s", line, r.Data) {
			assert.Contains(t, r.Error.Message, `another session holds "ha-boss" in pane "w14:p3"`)
			assert.Equal(t, "not_allowed", r.Error.Code)
		}
	}
	lb.th.failAgents(false)
	polled(t, lb.th.srv, 3)
	r := decodeReply(t, askLine(t, lb.sock, `{"v":1,"op":"board.peek","args":{}}`))
	require.NotNil(t, r.Error)
	assert.Equal(t, "not_allowed", r.Error.Code)
}

func TestLoneBossSkipsNameLookup(t *testing.T) {
	t.Parallel()
	m := &team.Model{PaneTerminals: placeTerminals(), Projects: []team.Project{{Name: "ha", Boss: []team.Worker{{Pane: team.Pane{ID: "w1:pB", Agent: "claude"}}}}}}
	h := &besideHerdr{Client: placeHerdr(t, false)}
	place := daemon.PlaceBoardCaller(func() (*team.Model, map[string]string) { return m, map[string]string{"ha": "ha-boss"} }, h, boardStat, 42)
	who, err := place(t.Context(), daemon.Peer{Known: true, UID: 42, PID: 101})
	require.NoError(t, err)
	assert.Equal(t, store.ReaderBoss, who.Reader)
	assert.Zero(t, h.asked.Load())
}

// A broken name lookup need not interrupt either boss. A fresh list can
// establish a takeover even when the last poll still names the old pane.
func TestBossListAfterFailedLookup(t *testing.T) {
	t.Parallel()
	for _, holder := range []string{"w1:pB", "w1:pE", "w1:pF", "w2:pB", ""} {
		t.Run("holder="+holder, func(t *testing.T) {
			t.Parallel()
			h, place := besideTeam(t, team.Worker{Pane: team.Pane{Agent: "claude"}})
			h.list = []herdr.AgentInfo{{PaneID: "w1:pE", Name: "next"}}
			if holder != "" {
				h.list = append(h.list, herdr.AgentInfo{PaneID: holder, Name: "ha-boss"})
			}
			for pid, other := range map[int]string{101: "w1:pE", 501: "w1:pB"} {
				who, err := place(pid)
				if holder == other {
					require.ErrorIs(t, err, daemon.ErrNotAllowed)
					assert.ErrorContains(t, err, holder)
				} else {
					require.NoError(t, err)
					assert.Equal(t, store.ReaderBoss, who.Reader)
				}
			}
		})
	}
}
