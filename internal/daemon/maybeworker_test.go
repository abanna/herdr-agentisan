package daemon_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// TestBossMailWaitsForAPossibleWorker (#370): herdr renewed the terminals, and
// a live worker's pane bears the boss's name in the boss's tab. While the poll
// cannot prove whose pane it is, whatever failed, the boss's mail is not typed
// there, send and team status say that it waits, and the worker is not lost.
// Once the poll can, the pane is the worker's again, and the boss gets the
// mail once, in a pane of its own.
func TestBossMailWaitsForAPossibleWorker(t *testing.T) {
	t.Parallel()
	const warning = "ha-boss is on pane w14:p1, which may still belong to a live worker, so nothing reaches the boss: %s. " +
		"If this lasts, remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name."
	// Each breaks what the poll needs and returns the repair. A log line it
	// names proves that the failure happened.
	for name, tc := range map[string]struct {
		broken func(t *testing.T, th *teamHerdr, dir string, startFails *atomic.Bool) (repair func())
		logged string
		silent bool // the commands cannot say why: no failure, or no rows to read
	}{
		"control: the poll proves the worker": {silent: true},
		"the rows cannot be read back": {silent: true, logged: "read workers again after the reconcile", broken: func(t *testing.T, th *teamHerdr, dir string, _ *atomic.Bool) func() {
			raw := rawDB(t, dir, th)
			t.Cleanup(func() { assert.NoError(t, raw.Close()) })
			midPoll(th, func() {
				_, err := raw.ExecContext(t.Context(), "ALTER TABLE workers RENAME COLUMN grp TO grp_away")
				assert.NoError(t, err)
			})
			return func() { execDB(t, dir, th, "ALTER TABLE workers RENAME COLUMN grp_away TO grp") }
		}},
		"the new terminal cannot be saved": {logged: "re-key the worker", broken: func(t *testing.T, th *teamHerdr, dir string, _ *atomic.Bool) func() {
			execDB(t, dir, th, "CREATE TRIGGER no_rekey BEFORE UPDATE OF terminal_id ON workers BEGIN SELECT RAISE(ABORT, 'full'); END")
			return func() { execDB(t, dir, th, "DROP TRIGGER no_rekey") }
		}},
		"herdr cannot describe the pane": {logged: "read a pane's shell", broken: func(_ *testing.T, th *teamHerdr, _ string, _ *atomic.Bool) func() {
			th.setShell("w14:p1", 4242, true)
			return func() { th.setShell("w14:p1", 4242, false) }
		}},
		"herdr knows no shell yet": {broken: func(_ *testing.T, th *teamHerdr, _ string, _ *atomic.Bool) func() {
			th.setShell("w14:p1", 0, false)
			return func() { th.setShell("w14:p1", 4242, false) }
		}},
		"the shell's start time cannot be read": {logged: "read the start time of a pane's shell", broken: func(_ *testing.T, _ *teamHerdr, _ string, startFails *atomic.Bool) func() {
			startFails.Store(true)
			return func() { startFails.Store(false) }
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			th, pr, dir := haTeam(t)
			th.mu.Lock()
			th.panes = append(slices.Clone(th.panes), map[string]any{"pane_id": "w14:p3", "terminal_id": "term_w14:p3", "workspace_id": "w14", "tab_id": "w14:t1", "agent": "claude", "agent_status": "idle"})
			th.mu.Unlock()
			th.setShell("w14:p1", 4242, false)
			seedRow(t, dir, th, "ha-coder-9", "w14:p1", "old_terminal", 4242, 9)
			st := stateStore(t, dir, th)
			mail := sent(t, st, haBoss, coder, "for the boss only")
			// Served after the boss, and it needs no worker row: once it is
			// delivered, the dispatcher has judged the boss's mail.
			marker := sent(t, st, notes, store.Daemon, "after the boss")

			var startFails atomic.Bool
			repair := func() {}
			if tc.broken != nil {
				repair = tc.broken(t, th, dir, &startFails)
			}
			starts := &procs{start: map[int]uint64{os.Getpid(): 77, 4242: 9}}
			o := teamOpts(t, dir, th, workforceConfig(t))
			o.Poll = 300 * time.Millisecond
			o.Hooks.StartTime = func(pid int) (uint64, error) {
				if pid == 4242 && startFails.Load() {
					return 0, errors.New("too many open files")
				}
				return starts.startTime(pid)
			}
			var logs lockedLog
			o.Logger = zerolog.New(&logs)
			serving(t, o, th.fakeHerdr)
			sock := socketPath(t, dir, th.path)
			waits := func(why string) {
				t.Helper()
				got := stateOf(t, st, mail.ID)
				assert.Equal(t, store.MessageQueued, got.State, why)
				assert.Zero(t, got.Attempts, why)
				assert.Empty(t, pr.to("w14:p1"), "typed into ha-coder-9's pane %s", why)
			}

			eventuallyState(t, st, marker.ID, store.MessageDelivered)
			waits("while it is unproven")
			assert.Contains(t, logs.String(), tc.logged)
			if !tc.silent {
				assert.Equal(t, []string{fmt.Sprintf(warning, "1 message waits")}, haStatus(t, sock).Warnings, "team status")
				data, err := daemon.Workforce(t.Context(), sock, daemon.OpSend, workforce.SendRequest{To: "boss", Body: "two", CallerPane: "w14:p2"})
				require.NoError(t, err)
				var res workforce.SendResult
				require.NoError(t, json.Unmarshal(data, &res))
				assert.Equal(t, []string{fmt.Sprintf(warning, "2 messages wait")}, res.Warnings, "send")
			}

			repair()
			eventually(t, dir, th, "ha-coder-9", workerRow{Pane: "w14:p1", Terminal: "term_w14:p1", Status: "active", ShellPID: 4242, ShellStart: 9})
			polled(t, th.srv, 2)
			waits("once it is the worker's")

			th.setAgents(named("w14:p1", "ha-coder-9"), named("w14:p2", "ha-coder-1"), named("w14:p3", "ha-boss"))
			assert.EqualValues(t, 1, eventuallyState(t, st, mail.ID, store.MessageDelivered).Attempts)
			assert.Empty(t, pr.to("w14:p1"))
			assert.NotEmpty(t, pr.to("w14:p3"), "the boss's own pane")
		})
	}
}

// TestAHeldPaneIsFreedByAnotherShell (#370): a stale row points at the real
// boss's own pane. Its mail waits while herdr cannot describe the pane. Once
// the poll reads another shell there, the row is lost, the warning ends, and
// the mail lands in that same pane once, with no rename.
func TestAHeldPaneIsFreedByAnotherShell(t *testing.T) {
	t.Parallel()
	th, pr, dir := haTeam(t)
	seedRow(t, dir, th, "ha-coder-9", "w14:p1", "old_terminal", 4242, 9)
	th.setShell("w14:p1", 5151, true)
	st := stateStore(t, dir, th)
	mail := sent(t, st, haBoss, coder, "for the boss")
	marker := sent(t, st, notes, store.Daemon, "after the boss")
	o := teamOpts(t, dir, th, workforceConfig(t))
	o.Hooks.StartTime = (&procs{start: map[int]uint64{os.Getpid(): 77, 5151: 3}}).startTime
	serving(t, o, th.fakeHerdr)
	sock := socketPath(t, dir, th.path)

	eventuallyState(t, st, marker.ID, store.MessageDelivered)
	polled(t, th.srv, 2)
	require.Equal(t, store.MessageQueued, stateOf(t, st, mail.ID).State)
	require.Empty(t, pr.to("w14:p1"))
	require.Len(t, haStatus(t, sock).Warnings, 1, "held and said")

	th.setShell("w14:p1", 5151, false)
	assert.EqualValues(t, 1, eventuallyState(t, st, mail.ID, store.MessageDelivered).Attempts)
	polled(t, th.srv, 2)
	assert.Equal(t, store.StatusLost, row(t, dir, th, "ha-coder-9").Status)
	assert.Len(t, pr.to("w14:p1"), 1, "typed once, into the pane that was held")
	assert.Empty(t, haStatus(t, sock).Warnings)
}

// TestBossMailWaitsForAWorkerWithNoShell (#370): herdr renewed the terminals
// before the poll recorded a live worker's shell, and the worker's pane bears
// the boss's name. Nothing proves whose pane it is, so while the row stays
// active the pane gets no boss mail and no boss access to the board, and team
// status names it. Each reconcile judges the row again. A row lost, retired or
// handed off no longer holds that pane, so the mail then goes there, once, as
// it does to any unbound pane with the boss's name. A row whose terminal is
// listed again binds the pane, and the mail still waits.
func TestBossMailWaitsForAWorkerWithNoShell(t *testing.T) {
	t.Parallel()
	const pane, worker = "w14:p1", "ha-coder-9"
	pid := int64(os.Getpid())
	for name, tc := range map[string]struct {
		pending bool // a handoff of the worker is pending; else saving "lost" fails
		settle  func(t *testing.T, th *teamHerdr, dir string, st *store.Store, handoff int64)
		row     workerRow
		stays   bool // the pane is proven the worker's: the mail waits for the boss's own
	}{
		"saving lost fails, then works": {
			settle: func(t *testing.T, th *teamHerdr, dir string, _ *store.Store, _ int64) {
				execDB(t, dir, th, "DROP TRIGGER no_lost")
			},
			row: workerRow{Pane: pane, Terminal: "old_terminal", Status: store.StatusLost},
		},
		"saving lost fails, then the worker is retired": {
			settle: func(t *testing.T, th *teamHerdr, dir string, _ *store.Store, _ int64) {
				execDB(t, dir, th, "UPDATE workers SET status = 'retired', retired_at = 1 WHERE logical_id = ?", worker)
			},
			row: workerRow{Pane: pane, Terminal: "old_terminal", Status: store.StatusRetired},
		},
		"saving lost fails, then the poll records its shell": {
			settle: func(_ *testing.T, th *teamHerdr, _ string, _ *store.Store, _ int64) {
				th.setPane(pane, "terminal_id", "old_terminal")
			},
			row:   workerRow{Pane: pane, Terminal: "old_terminal", Status: store.StatusActive, ShellPID: pid, ShellStart: 77},
			stays: true,
		},
		"a handoff is pending, then fails": {
			pending: true,
			settle: func(t *testing.T, _ *teamHerdr, _ string, st *store.Store, handoff int64) {
				require.NoError(t, st.FailHandoff(t.Context(), handoff, time.Now()))
			},
			row: workerRow{Pane: pane, Terminal: "old_terminal", Status: store.StatusLost},
		},
		"a handoff is pending, then completes": {
			pending: true,
			settle: func(t *testing.T, _ *teamHerdr, _ string, st *store.Store, handoff int64) {
				require.NoError(t, st.CompleteHandoff(t.Context(), handoff, time.Now()))
			},
			row: workerRow{Pane: "w14:p3", Terminal: "term_w14:p3", Status: store.StatusActive, ShellPID: 5151, ShellStart: 3},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			th, pr, dir := haTeam(t)
			th.mu.Lock()
			th.panes = append(slices.Clone(th.panes), map[string]any{"pane_id": "w14:p3", "terminal_id": "term_w14:p3", "workspace_id": "w14", "tab_id": "w14:t1", "agent": "claude", "agent_status": "idle"})
			th.mu.Unlock()
			// The test's own process runs in the pane, so its board commands
			// are that pane's.
			th.setShell(pane, uint32(pid), false) //nolint:gosec // a pid fits
			th.setShell("w14:p3", 5151, false)
			seedRow(t, dir, th, worker, pane, "old_terminal", 0, 0)
			st := stateStore(t, dir, th)
			var handoff int64
			if tc.pending {
				var err error
				handoff, err = st.BeginHandoff(t.Context(), worker, "w14:p3", "term_w14:p3", time.Now())
				require.NoError(t, err)
			} else {
				execDB(t, dir, th, "CREATE TRIGGER no_lost BEFORE UPDATE OF status ON workers WHEN NEW.status = 'lost' BEGIN SELECT RAISE(ABORT, 'full'); END")
			}
			mail := sent(t, st, haBoss, coder, "for the boss only")
			marker := sent(t, st, notes, store.Daemon, "after the boss")
			o := teamOpts(t, dir, th, workforceConfig(t))
			o.Hooks.StartTime = (&procs{start: map[int]uint64{os.Getpid(): 77, 5151: 3}}).startTime
			serving(t, o, th.fakeHerdr)
			sock := socketPath(t, dir, th.path)

			eventuallyState(t, st, marker.ID, store.MessageDelivered)
			polled(t, th.srv, 2)
			assert.Equal(t, store.StatusActive, row(t, dir, th, worker).Status)
			assert.Equal(t, store.MessageQueued, stateOf(t, st, mail.ID).State)
			assert.Empty(t, pr.to(pane), "typed into the worker's pane")
			assert.Equal(t, []string{"ha-boss is on pane w14:p1, which may still belong to a live worker, so nothing reaches the boss: 1 message waits. " +
				"If this lasts, remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name."}, haStatus(t, sock).Warnings)
			// Asked once: daemon.Workforce asks again while it is not_ready.
			board := decodeReply(t, askLine(t, sock, `{"v":1,"op":"board.read","args":{"all":true}}`))
			if assert.False(t, board.OK, "the worker read the board as the boss") {
				assert.Equal(t, "not_ready", board.Error.Code)
			}
			if t.Failed() {
				return
			}

			tc.settle(t, th, dir, st, handoff)
			eventually(t, dir, th, worker, tc.row)
			lands := pane
			if tc.stays {
				polled(t, th.srv, 2)
				require.Equal(t, store.MessageQueued, stateOf(t, st, mail.ID).State, "the pane is the worker's")
				lands = "w14:p3"
				th.setAgents(named(pane, worker), named("w14:p2", "ha-coder-1"), named(lands, "ha-boss"))
			}
			assert.EqualValues(t, 1, eventuallyState(t, st, mail.ID, store.MessageDelivered).Attempts)
			assert.Len(t, pr.to(lands), 1, "typed once")
			assert.NotContains(t, fmt.Sprint(haStatus(t, sock).Warnings), "may still belong")
		})
	}
}

// TestARealBossNeverWaits (#370): the daemon polls once, so one poll's hold
// would keep the mail for good. A start with 15 healthy workers, half with no
// shell recorded yet and one whose row still names the boss's pane as its
// last, holds and warns of nothing. Nor does a worker that poll marks lost, or
// one with a handoff pending whose recorded shell is not the pane's.
func TestARealBossNeverWaits(t *testing.T) {
	t.Parallel()
	for name, seed := range map[string]func(t *testing.T, th *teamHerdr, dir string){
		"15 healthy workers": func(t *testing.T, th *teamHerdr, dir string) {
			agents := []map[string]any{named("w14:p1", "ha-boss"), named("w14:p2", "ha-coder-1")}
			for i := 2; i <= 15; i++ {
				id, pane, tab := fmt.Sprintf("ha-coder-%d", i), fmt.Sprintf("w14:p%d", 10+i), fmt.Sprintf("w14:t%d", 10+i)
				th.mu.Lock()
				th.tabs = append(slices.Clone(th.tabs), map[string]any{"tab_id": tab, "workspace_id": "w14", "label": id})
				th.panes = append(slices.Clone(th.panes), map[string]any{"pane_id": pane, "terminal_id": "term_" + pane, "workspace_id": "w14", "tab_id": tab, "agent": "claude", "agent_status": "idle"})
				th.mu.Unlock()
				agents = append(agents, named(pane, id))
				hint, shell := pane, int64(0)
				if i == 15 {
					hint = "w14:p1"
				} else if i%2 == 0 {
					shell = 4242
				}
				seedRow(t, dir, th, id, hint, "term_"+pane, shell, 9)
			}
			th.setAgents(agents...)
		},
		"a handoff pending, and another shell in the worker's old pane": func(t *testing.T, th *teamHerdr, dir string) {
			th.setShell("w14:p1", 5151, false)
			seedRow(t, dir, th, "ha-coder-9", "w14:p1", "old_terminal", 4242, 9)
			_, err := stateStore(t, dir, th).BeginHandoff(t.Context(), "ha-coder-9", "w14:p3", "term_w14:p3", time.Now())
			require.NoError(t, err)
		},
		"a worker marked lost at once": func(t *testing.T, th *teamHerdr, dir string) {
			seedRow(t, dir, th, "ha-coder-9", "w14:p1", "old_terminal", 0, 0)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			th, pr, dir := haTeam(t)
			seed(t, th, dir)
			st := stateStore(t, dir, th)
			mail := sent(t, st, haBoss, coder, "for the boss")
			o := teamOpts(t, dir, th, workforceConfig(t))
			o.Poll = time.Hour
			o.Hooks.StartTime = (&procs{start: map[int]uint64{os.Getpid(): 77, 5151: 3}}).startTime
			serving(t, o, th.fakeHerdr)
			eventuallyState(t, st, mail.ID, store.MessageDelivered)
			assert.Len(t, pr.to("w14:p1"), 1)
			assert.Empty(t, haStatus(t, socketPath(t, dir, th.path)).Warnings)
		})
	}
}

// TestAHandoffEndingInThePollHolds (#370): a handoff of a worker with no
// recorded shell ends between the poll's read of the rows and its reconcile.
// The poll goes by the row it read, so it neither marks the worker lost nor
// lets the boss's mail into its pane. The next one judges the row again.
func TestAHandoffEndingInThePollHolds(t *testing.T) {
	t.Parallel()
	th, pr, dir := haTeam(t)
	seedRow(t, dir, th, "ha-coder-9", "w14:p1", "old_terminal", 0, 0)
	st := stateStore(t, dir, th)
	handoff, err := st.BeginHandoff(t.Context(), "ha-coder-9", "w14:p3", "term_w14:p3", time.Now())
	require.NoError(t, err)
	mail := sent(t, st, haBoss, coder, "for the boss only")
	marker := sent(t, st, notes, store.Daemon, "after the boss")
	ended := midPoll(th, func() { assert.NoError(t, st.FailHandoff(t.Context(), handoff, time.Now())) })
	o := teamOpts(t, dir, th, workforceConfig(t))
	o.Poll = time.Hour // the one poll the handoff ends in
	serving(t, o, th.fakeHerdr)

	eventuallyState(t, st, marker.ID, store.MessageDelivered)
	require.True(t, ended.Load(), "the handoff ended in the poll")
	assert.Equal(t, store.StatusActive, row(t, dir, th, "ha-coder-9").Status)
	assert.Equal(t, store.MessageQueued, stateOf(t, st, mail.ID).State)
	assert.Empty(t, pr.to("w14:p1"), "typed into the worker's pane")
	assert.Len(t, haStatus(t, socketPath(t, dir, th.path)).Warnings, 1, "held and said")
}
