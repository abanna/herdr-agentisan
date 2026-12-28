package daemon_test

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/telemetry"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

func TestWorkerCheckDuringDrain(t *testing.T) {
	t.Parallel()
	for _, board := range []bool{false, true} {
		t.Run(map[bool]string{true: "board", false: "typed"}[board], func(t *testing.T) {
			cfg := boardOn()
			if board {
				cfg = boardOn("ha")
			}
			model := haModel(bossPane(haBoss.ID, "claude"))
			batch := notice.NewBatcher(cfg)
			batch.Mutes = notice.NewMutes()
			_, err := batch.Mutes.Mute(*model, coder.ID, time.Hour, time.Now())
			require.NoError(t, err)
			r := newBoardRig(t, []settings.Team{haTabs}, cfg, batch)
			first := sent(t, r.st, coder, haBoss, "first")
			m := sent(t, r.st, coder, haBoss, "private")
			r.p.EndPoll(model)
			release := r.pr.hold(t, coder.ID)
			done := make(chan struct{})
			go func() {
				defer close(done)
				r.p.Pass()
			}()
			require.Contains(t, r.pr.next(t).Text, first.ID)
			r.th.setAgents(named("w14:p1", haBoss.ID), named("w14:p9", coder.ID))
			release()
			select {
			case <-done:
			case <-time.After(ready):
				t.Fatal("drain stuck")
			}
			assert.Empty(t, r.pr.to("w14:p9"))
			require.Equal(t, store.MessageQueued, stateOf(t, r.st, m.ID).State)
			assert.Equal(t, []string{coder.ID}, promptTargets(t, r.th))
			require.Len(t, r.pr.all(), 1)
			r.p.Pass()
			r.restart()
			r.poll(model)
			r.p.Pass()
			r.th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", coder.ID))
			r.poll(model)
			r.p.Pass()
			assert.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
			assert.Empty(t, r.pr.to("w14:p9"))
			got := r.pr.to("w14:p2")
			require.Len(t, got, 2)
			assert.Contains(t, got[1].Text, m.ID)
			var alert string
			if board {
				assert.Empty(t, r.pr.to("w14:p1"))
				posts := r.posts(t, "ha")
				require.Len(t, posts, 1)
				alert = posts[0].Body
			} else {
				require.Len(t, r.pr.to("w14:p1"), 1)
				alert = r.pr.to("w14:p1")[0].Text
			}
			assert.Contains(t, alert, coder.ID)
			assert.Contains(t, alert, "herdr-agentisan team status")
			assert.Contains(t, alert, "handoff")
			assert.Contains(t, alert, "herdr agent rename <pane> "+coder.ID)
			assert.NotContains(t, alert, "private")
		})
	}
}

func TestWorkerCheckSlow(t *testing.T) {
	t.Parallel()
	for _, n := range []int32{1, 2} {
		t.Run(map[int32]string{1: "transient", 2: "persistent"}[n], func(t *testing.T) {
			t.Parallel()
			r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
			var calls atomic.Int32
			r.th.mu.Lock()
			r.th.onCall = func(method string) {
				if method == "agent.get" && calls.Add(1) <= n {
					time.Sleep(350 * time.Millisecond)
				}
			}
			r.th.mu.Unlock()
			m := sent(t, r.st, coder, haBoss, "slow")
			r.p.EndPoll(haModel(bossPane(haBoss.ID, "claude")))
			for range n {
				r.p.Pass()
				require.Equal(t, store.MessageQueued, stateOf(t, r.st, m.ID).State)
				require.Empty(t, promptTargets(t, r.th))
			}
			r.p.Pass()
			r.p.Pass()
			assert.Len(t, r.pr.to("w14:p1"), int(n)-1)
			assert.Len(t, r.pr.to("w14:p2"), 1)
			assert.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
		})
	}
}

func TestWorkerCheckTerminalAndMove(t *testing.T) {
	t.Parallel()
	r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
	m := sent(t, r.st, coder, haBoss, "move")
	other := named("w14:p2", coder.ID)
	other["terminal_id"] = "replacement"
	r.th.setAgents(other)
	model := haModel()
	r.poll(model)
	require.Empty(t, promptTargets(t, r.th), "same pane id, new terminal")
	moved := named("w20:p4", coder.ID)
	moved["terminal_id"] = "term_w14:p2"
	r.th.setAgents(moved)
	r.p.Pass()
	require.Len(t, r.pr.to("w20:p4"), 1, "the terminal moved intact")
	model = haModel()
	model.Projects[0].Groups[0].Workers[0].Pane.ID = "w20:p4"
	r.poll(model)
	require.Len(t, r.pr.to("w20:p4"), 1)
	assert.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
}

// Measure from the poll proof and the last agent lookup to the fake receiver.
// Require the lookup for every prompt. Timings are diagnostic only.
func TestWorkerCheckTiming(t *testing.T) {
	r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
	var lookup, receipt atomic.Int64
	base := time.Now()
	r.th.mu.Lock()
	r.th.onCall = func(method string) {
		switch method {
		case "agent.get":
			lookup.Store(time.Since(base).Nanoseconds())
		case "agent.prompt":
			receipt.Store(time.Since(base).Nanoseconds())
		}
	}
	r.th.mu.Unlock()
	var fromPoll, fromLook []time.Duration
	for range 40 {
		m := sent(t, r.st, coder, haBoss, "sample")
		lookup.Store(0)
		start := time.Since(base)
		r.poll(haModel())
		require.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
		fromPoll = append(fromPoll, time.Duration(receipt.Load())-start)
		require.Greater(t, lookup.Load(), start)
		require.Greater(t, receipt.Load(), lookup.Load())
		fromLook = append(fromLook, time.Duration(receipt.Load()-lookup.Load()))
	}
	require.Len(t, r.pr.to("w14:p2"), 40)
	for label, values := range map[string][]time.Duration{"poll": fromPoll, "agent.get": fromLook} {
		if len(values) != 0 {
			slices.Sort(values)
			t.Logf("%s to fake prompt receipt n=%d min=%v median=%v max=%v", label, len(values), values[0], (values[19]+values[20])/2, values[39])
		}
	}
}

func TestWorkerCheckBindingAfterClaim(t *testing.T) {
	for _, change := range []string{"generation", "project", "terminal_id", "status", "handoff", "retire", "poll"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
			m := sent(t, r.st, coder, haBoss, "binding")
			r.p.EndPoll(haModel())
			started := make(chan struct{}, 1)
			resume := make(chan struct{})
			r.th.mu.Lock()
			r.th.onCall = func(method string) {
				if method == "agent.get" {
					started <- struct{}{}
					<-resume
				}
			}
			r.th.mu.Unlock()
			done := make(chan struct{})
			go func() {
				defer close(done)
				r.p.Pass()
			}()
			select {
			case <-started:
			case <-done:
				t.Fatal("sent without checking the agent")
			case <-time.After(ready):
				t.Fatal("no lookup")
			}
			defer func() {
				select {
				case <-resume:
				default:
					close(resume)
				}
			}()
			require.Equal(t, store.MessageDispatching, stateOf(t, r.st, m.ID).State)
			switch change {
			case "generation":
				rawExec(t, r.db, "UPDATE workers SET generation = generation + 1")
			case "project":
				rawExec(t, r.db, "UPDATE workers SET project = 'other'")
			case "terminal_id":
				rawExec(t, r.db, "UPDATE workers SET terminal_id = 'different'")
			case "status":
				rawExec(t, r.db, "UPDATE workers SET status = 'lost'")
			case "retire":
				require.NoError(t, r.st.SetWorkerStatus(t.Context(), store.Worker{LogicalID: coder.ID}, store.StatusRetired, time.Now()))
			case "handoff":
				_, err := r.st.BeginHandoff(t.Context(), coder.ID, "w14:p3", "term_w14:p3", time.Now())
				require.NoError(t, err)
			case "poll":
				r.p.EndPoll(nil)
			}
			close(resume)
			<-done
			if change == "poll" {
				require.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State, "the starting poll and live row suffice")
				return
			}
			require.Empty(t, promptTargets(t, r.th))
			if change == "retire" || change == "handoff" || change == "status" {
				assert.Empty(t, r.rec.Events(), "a binding in transition must not raise an alert")
			}
			assert.Equal(t, store.MessageQueued, stateOf(t, r.st, m.ID).State)
		})
	}
}

// Stop a real in-process dispatcher with its claim safely requeued. A fresh
// daemon opens the same scratch database and waits for the verified name.
func TestWorkerCheckDaemonRestart(t *testing.T) {
	t.Parallel()
	th, p, dir := haTeam(t)
	st := stateStore(t, dir, th)
	cfg := workforceConfig(t)
	m := sent(t, st, coder, haBoss, "before restart")
	th.mu.Lock()
	th.onCall = func(method string) {
		if method == "agent.get" {
			th.setAgents(named("w14:p1", haBoss.ID), named("w14:p9", coder.ID))
		}
	}
	th.mu.Unlock()
	o := teamOpts(t, dir, th, cfg)
	run := serving(t, o, th.fakeHerdr)
	warn := p.next(t)
	require.Equal(t, "w14:p1", warn.Pane)
	require.Contains(t, warn.Text, coder.ID)
	run.cancel()
	require.NoError(t, run.wait(t, ready))
	require.Equal(t, store.MessageQueued, stateOf(t, st, m.ID).State)
	th.mu.Lock()
	th.onCall = nil
	th.mu.Unlock()
	serving(t, restarted(teamOpts(t, dir, th, cfg)), th.fakeHerdr)
	polled(t, th.srv, 2)
	require.Equal(t, store.MessageQueued, stateOf(t, st, m.ID).State)
	th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", coder.ID))
	eventuallyState(t, st, m.ID, store.MessageDelivered)
	polled(t, th.srv, 2)
	assert.Empty(t, p.to("w14:p9"))
	assert.Len(t, p.to("w14:p1"), 1)
	assert.Equal(t, []typed{{Target: coder.ID, Pane: "w14:p2", Text: "[msg " + m.ID + " from ha-boss] before restart"}}, p.to("w14:p2"))
}

// The store and agent can already agree about a completed handoff while
// the last poll still shows the old terminal. Extra wakes must not send an alert.
func TestWorkerCheckHandoffBetweenPollAndClaim(t *testing.T) {
	t.Parallel()
	r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
	h, err := r.st.BeginHandoff(t.Context(), coder.ID, "w14:p3", "term_w14:p3", time.Now())
	require.NoError(t, err)
	m := sent(t, r.st, coder, haBoss, "handoff")
	r.p.EndPoll(haModel(bossPane(haBoss.ID, "claude")))
	r.th.setAgents(named("w14:p1", haBoss.ID), named("w14:p3", coder.ID))
	require.NoError(t, r.st.CompleteHandoff(t.Context(), h, time.Now()))
	r.p.Pass()
	r.p.Pass()
	r.p.Pass()
	assert.Empty(t, r.pr.to("w14:p1"))
	require.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
	model := haModel(bossPane(haBoss.ID, "claude"))
	pane := &model.Projects[0].Groups[0].Workers[0].Pane
	pane.ID, pane.TerminalID = "w14:p3", "term_w14:p3"
	r.poll(model)
	r.p.Pass()
	assert.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
	assert.Len(t, r.pr.to("w14:p3"), 1)
	assert.Empty(t, r.pr.to("w14:p1"), "no false alarm")
}

func TestWorkerCheckPollFirst(t *testing.T) {
	for _, slow := range []bool{false, true} {
		t.Run(map[bool]string{false: "immediate", true: "after timeout"}[slow], func(t *testing.T) {
			t.Parallel()
			r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
			m := sent(t, r.st, coder, haBoss, "private")
			r.th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", "old"), named("w14:p9", coder.ID))
			if slow {
				var calls atomic.Int32
				r.th.mu.Lock()
				r.th.onCall = func(method string) {
					if method == "agent.get" && calls.Add(1) == 1 {
						time.Sleep(350 * time.Millisecond)
					}
				}
				r.th.mu.Unlock()
				r.poll(haModel(bossPane(haBoss.ID, "claude")))
				require.Empty(t, r.rec.Events())
			}
			before := stateOf(t, r.st, m.ID)
			model := haModel(bossPane(haBoss.ID, "claude"))
			model.Projects[0].Groups[0].Workers[0].Pane.Name = "old"
			r.p.EndPoll(model)
			require.True(t, r.p.TakeWake())
			r.p.Pass()
			assert.True(t, r.p.TakeWake(), "alert wakes dispatcher")
			require.Len(t, r.rec.Events(), 1)
			e := r.rec.Events()[0]
			assert.Equal(t, telemetry.EventMessageQueued, e.Name)
			assert.Equal(t, haBoss.ID, e.Attrs["agentisan.message.to.id"])
			r.restart()
			r.poll(model)
			r.p.Pass()
			assert.Equal(t, before.Attempts, stateOf(t, r.st, m.ID).Attempts)
			assert.Equal(t, store.MessageQueued, stateOf(t, r.st, m.ID).State)
			require.Len(t, r.pr.all(), 1)
			require.Len(t, r.pr.to("w14:p1"), 1)
			assert.Contains(t, r.pr.to("w14:p1")[0].Text, coder.ID)
			r.th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", coder.ID))
			r.p.Pass()
			require.Empty(t, r.pr.to("w14:p2"), "the poll must still prove the name")
			r.poll(haModel(bossPane(haBoss.ID, "claude")))
			r.p.Pass()
			require.Len(t, r.pr.to("w14:p2"), 1)
			assert.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
			assert.Len(t, r.pr.to("w14:p1"), 1)
		})
	}
}

func TestWorkerCheckProjectRename(t *testing.T) {
	t.Parallel()
	renamed := haTabs
	renamed.Project = "hb"
	r := newBoardRig(t, []settings.Team{renamed}, boardOn(), nil)
	model := haModel(bossPane(haBoss.ID, "claude"))
	model.Projects[0].Name = "hb"
	m := sent(t, r.st, coder, haBoss, "rename")
	r.poll(model)
	require.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
}

func TestWorkerCheckLookup(t *testing.T) {
	for _, wrongName := range []bool{true, false} {
		t.Run(map[bool]string{true: "wrong name", false: "unavailable"}[wrongName], func(t *testing.T) {
			t.Parallel()
			r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
			r.th.mu.Lock()
			if wrongName {
				r.th.getName = "different"
			} else {
				r.th.getError = "server_unavailable"
			}
			r.th.mu.Unlock()
			m := sent(t, r.st, coder, haBoss, "lookup")
			r.poll(haModel(bossPane(haBoss.ID, "claude")))
			require.Equal(t, store.MessageQueued, stateOf(t, r.st, m.ID).State)
			r.th.mu.Lock()
			r.th.getError, r.th.getName = "", ""
			r.th.mu.Unlock()
			r.p.Pass()
			r.p.Pass()
			assert.Equal(t, store.MessageDelivered, stateOf(t, r.st, m.ID).State)
			if wrongName {
				assert.Len(t, r.pr.to("w14:p1"), 1)
			} else {
				assert.Empty(t, r.pr.to("w14:p1"))
			}
		})
	}
}

// A free name belongs to the existing name_missing notice. A name on
// another terminal needs a separate alert, even if that notice is enabled.
func TestWorkerCheckNameMissing(t *testing.T) {
	for _, taken := range []bool{true, false} {
		t.Run(map[bool]string{true: "taken", false: "free"}[taken], func(t *testing.T) {
			t.Parallel()
			th, p, dir := haTeam(t)
			st := stateStore(t, dir, th)
			unnamed := named("w14:p2", "")
			unnamed["terminal_id"] = "term_w14:p2"
			agents := []map[string]any{named("w14:p1", haBoss.ID), unnamed}
			if taken {
				agents = append(agents, named("w14:p9", coder.ID))
			}
			th.setAgents(agents...)
			m := sent(t, st, coder, haBoss, "private")
			cfg := strings.Replace(quietNotices, "\"name_missing\", ", "", 1)
			require.NotEqual(t, quietNotices, cfg)
			serving(t, teamOpts(t, dir, th, haNotices(t, cfg)), th.fakeHerdr)
			first := p.next(t)
			require.Equal(t, "w14:p1", first.Pane)
			assert.Contains(t, first.Text, "Mail for "+coder.ID+" waits")
			assert.Equal(t, !taken, strings.Contains(first.Text, "session has no name"))
			polled(t, th.srv, 4)
			require.Len(t, p.all(), 1)
			got := stateOf(t, st, m.ID)
			assert.Equal(t, store.MessageQueued, got.State)
			assert.Zero(t, got.Attempts)
		})
	}
}

// Several sends can wake the dispatcher before the poll that reports
// name_missing. Do not also send a binding alert for the same free name.
func TestWorkerCheckClearedBetweenPollAndClaim(t *testing.T) {
	t.Parallel()
	r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
	m := sent(t, r.st, coder, haBoss, "private")
	r.p.EndPoll(haModel(bossPane(haBoss.ID, "claude")))
	r.th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", ""))
	for range 3 {
		r.p.Pass()
	}
	require.Equal(t, store.MessageQueued, stateOf(t, r.st, m.ID).State)
	assert.Empty(t, r.pr.all(), "leave a free name to name_missing")
	r.th.setAgents(named("w14:p1", haBoss.ID), named("w14:p9", coder.ID))
	r.p.Pass()
	r.p.Pass()
	assert.Empty(t, r.pr.to("w14:p9"))
	assert.Len(t, r.pr.to("w14:p1"), 1, "a stranger taking the name is a new condition")
}

func TestWorkerCheckUnresolvedPoll(t *testing.T) {
	for _, problem := range []string{"ambiguous", "slow", "unavailable"} {
		t.Run(problem, func(t *testing.T) {
			t.Parallel()
			r := newBoardRig(t, []settings.Team{haTabs}, boardOn(), nil)
			model := haModel(bossPane(haBoss.ID, "claude"))
			model.Projects[0].Groups[0].Workers[0].Pane.Name = "old"
			m := sent(t, r.st, coder, haBoss, "private")
			r.th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", "old"), named("w14:p8", coder.ID), named("w14:p9", coder.ID))
			r.th.mu.Lock()
			switch problem {
			case "slow":
				r.th.onCall = func(method string) {
					if method == "agent.get" {
						time.Sleep(300 * time.Millisecond)
					}
				}
			case "unavailable":
				r.th.getError = "server_unavailable"
			}
			r.th.mu.Unlock()
			r.poll(model)
			if problem != "ambiguous" {
				for range 3 {
					require.Empty(t, r.rec.Events(), "a failed lookup cannot confirm a conflict")
					require.Empty(t, promptTargets(t, r.th))
					got := stateOf(t, r.st, m.ID)
					require.Equal(t, store.MessageQueued, got.State)
					require.Zero(t, got.Attempts)
					r.p.Pass()
				}
				require.Empty(t, r.rec.Events())
				r.th.mu.Lock()
				r.th.getError, r.th.onCall = "", nil
				r.th.mu.Unlock()
				r.p.Pass() // the two strangers are now visible
			}
			require.Len(t, r.rec.Events(), 1)
			r.p.Pass()
			r.p.Pass()
			got := stateOf(t, r.st, m.ID)
			assert.Zero(t, got.Attempts)
			assert.Equal(t, store.MessageQueued, got.State)
			require.Len(t, r.pr.all(), 1)
			assert.Equal(t, "w14:p1", r.pr.all()[0].Pane)
			assert.Contains(t, r.pr.all()[0].Text, coder.ID)
		})
	}
}

// The poll holds the message while every agent.get times out. Even a fresh
// daemon must resume checking the same queued message without another send.
func TestWorkerCheckPollRecovery(t *testing.T) {
	for _, restart := range []bool{false, true} {
		for _, stranger := range []bool{false, true} {
			name := map[bool]string{false: "running", true: "restart"}[restart]
			name += map[bool]string{false: "/worker", true: "/stranger"}[stranger]
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				th, p, dir := haTeam(t)
				st := stateStore(t, dir, th)
				m := sent(t, st, coder, haBoss, "private")
				th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", "old"), named("w14:p9", coder.ID))
				var calls atomic.Int32
				th.mu.Lock()
				th.onCall = func(method string) {
					if method == "agent.get" {
						calls.Add(1)
						time.Sleep(350 * time.Millisecond)
					}
				}
				th.mu.Unlock()
				o := teamOpts(t, dir, th, workforceConfig(t))
				run := serving(t, o, th.fakeHerdr)
				held := func() {
					t.Helper()
					before := calls.Load()
					require.Eventually(t, func() bool { return calls.Load() >= before+3 }, ready, 5*time.Millisecond)
					got := stateOf(t, st, m.ID)
					require.Equal(t, store.MessageQueued, got.State)
					require.Zero(t, got.Attempts)
					require.Empty(t, promptTargets(t, th))
				}
				held()
				if restart {
					run.cancel()
					require.NoError(t, run.wait(t, ready))
					serving(t, restarted(o), th.fakeHerdr)
					held()
				}
				if !stranger {
					th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", coder.ID))
				}
				th.mu.Lock()
				th.onCall = nil
				th.mu.Unlock()
				first := p.next(t)
				polled(t, th.srv, 4)
				require.Len(t, p.all(), 1)
				if stranger {
					require.Equal(t, []string{haBoss.ID}, promptTargets(t, th))
					assert.Equal(t, "w14:p1", first.Pane)
					assert.Contains(t, first.Text, "Mail for "+coder.ID+" waits")
					assert.NotContains(t, first.Text, "private")
					got := stateOf(t, st, m.ID)
					assert.Equal(t, store.MessageQueued, got.State)
					assert.Zero(t, got.Attempts)
					return
				}
				require.Equal(t, []string{coder.ID}, promptTargets(t, th))
				assert.Equal(t, "w14:p2", first.Pane)
				assert.Contains(t, first.Text, m.ID)
				assert.Contains(t, first.Text, "private")
				assert.Equal(t, store.MessageDelivered, stateOf(t, st, m.ID).State)
			})
		}
	}
}

func TestHeldMailStaysVisible(t *testing.T) {
	for _, scenario := range []string{"refused", "unanswered", "restarted"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			th, p, dir := haTeam(t)
			st := stateStore(t, dir, th)
			ctx := t.Context()
			m, err := st.Send(ctx, coder, haBoss, "private payload", time.Now().Add(-2*time.Minute))
			require.NoError(t, err)
			th.setAgents(named("w14:p1", haBoss.ID), named("w14:p9", coder.ID))
			if scenario == "unanswered" {
				p.setAfter(haBoss.ID, errReply("timeout", "timed out"))
			} else {
				p.setRefuse(haBoss.ID, "agent_blocked")
			}
			cfg := workforceConfig(t)
			run := serving(t, teamOpts(t, dir, th, cfg), th.fakeHerdr)
			require.Eventually(t, func() bool { return prompts(th.srv) > 0 }, ready, time.Millisecond)
			ids := messageIDs(t, dir, th)
			require.Len(t, ids(), 2)
			alert := ids()[1]
			if scenario == "restarted" {
				run.cancel()
				require.NoError(t, run.wait(t, ready))
				// Leave the alert mid-dispatch as a crash would.
				claimed, ok, err := st.Claim(ctx, haBoss, time.Now())
				require.NoError(t, err)
				require.True(t, ok)
				require.Equal(t, alert, claimed.ID)
				p.setRefuse(haBoss.ID, "")
				serving(t, restarted(teamOpts(t, dir, th, cfg)), th.fakeHerdr)
				assert.Equal(t, daemon.RecoveredReason, eventuallyState(t, st, alert, store.MessageFailed).Reason)
			}
			polled(t, th.srv, 3)
			if scenario == "refused" {
				require.Greater(t, stateOf(t, st, alert).Attempts, 1)
			} else if scenario == "unanswered" {
				eventuallyState(t, st, alert, store.MessageFailed)
			}
			status := func() string {
				t.Helper()
				data, err := daemon.Workforce(ctx, socketPath(t, dir, th.path), daemon.OpTeamStatus, workforce.StatusRequest{})
				require.NoError(t, err)
				return string(data)
			}
			got := status()
			assert.Contains(t, got, m.ID)
			assert.Contains(t, got, "worker binding could not be verified")
			assert.NotContains(t, got, m.Body)
			held := stateOf(t, st, m.ID)
			assert.Equal(t, m.Body, held.Body)
			assert.Equal(t, store.MessageQueued, held.State)
			th.setAgents(named("w14:p1", haBoss.ID), named("w14:p2", coder.ID))
			eventuallyState(t, st, m.ID, store.MessageDelivered)
			polled(t, th.srv, 2)
			assert.NotContains(t, status(), "waiting_mail")
			assert.Empty(t, p.to("w14:p9"))
			assert.Len(t, p.to("w14:p1"), map[string]int{"unanswered": 1}[scenario])
			assert.Equal(t, []typed{{Target: coder.ID, Pane: "w14:p2", Text: "[msg " + m.ID + " from ha-boss] " + m.Body}}, p.to("w14:p2"))
		})
	}
}
