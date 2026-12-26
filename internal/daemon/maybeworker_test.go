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
