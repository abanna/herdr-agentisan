package daemon_test

import (
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/store"
)

// A worker named ha-boss in the boss tab must not receive the boss's
// queued mail, even if the first poll cannot read its binding (#359, #264).
func TestBossMailWaitsForWorkerRows(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		failures int
	}{
		{"readable", 0},
		{"first_read_fails", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			th, pr, dir := haTeam(t)
			seedRow(t, dir, th, "ha-coder-9", "w14:p1", "term_w14:p1", 0, 0)
			st := stateStore(t, dir, th)
			mail := sent(t, st, haBoss, coder, "for the boss only")
			// Recipients are served oldest first. This terminal needs no
			// worker row and proves the dispatcher got past the boss.
			marker := sent(t, st, notes, store.Daemon, "after the boss")
			var logs lockedLog
			o := teamOpts(t, dir, th, workforceConfig(t))
			o.Logger = zerolog.New(&logs)
			o.Poll = time.Hour // only the initial poll

			if tc.failures != 0 {
				execDB(t, dir, th, "ALTER TABLE workers RENAME TO workers_away")
				raw := rawDB(t, dir, th)
				t.Cleanup(func() { assert.NoError(t, raw.Close()) })
				// workspace.list follows Workers and precedes model building.
				// Restore the table before the dispatcher can see the model.
				midPoll(th, func() {
					_, err := raw.ExecContext(t.Context(), "ALTER TABLE workers_away RENAME TO workers")
					assert.NoError(t, err)
				})
			}
			serving(t, o, th.fakeHerdr)
			eventuallyState(t, st, marker.ID, store.MessageDelivered)
			require.Equal(t, tc.failures, strings.Count(logs.String(), "team poll: read workers"), logs.String())
			if tc.failures != 0 {
				assert.Contains(t, logs.String(), "messages wait: the team poll could not read the worker rows")
			}
			require.Equal(t, workerRow{Pane: "w14:p1", Terminal: "term_w14:p1", Status: store.StatusActive},
				row(t, dir, th, "ha-coder-9"))
			got := stateOf(t, st, mail.ID)
			assert.Empty(t, pr.to("w14:p1"), "boss message %s typed into ha-coder-9's pane", mail.ID)
			assert.Equal(t, store.MessageQueued, got.State, "boss message %s, attempts %d", mail.ID, got.Attempts)
		})
	}
}

func TestBossMailResumesAfterEmptyWorkerRead(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	withTeam(th)
	th.setAgents(named("w14:p1", "ha-boss"))
	pr := newPrompter(th)
	dir := shortDir(t)
	st := stateStore(t, dir, th)
	serving(t, teamOpts(t, dir, th, workforceConfig(t)), th.fakeHerdr)
	polled(t, th.srv, 2)

	// Break Workers after a good poll. Claim still works without grp,
	// so the later terminal delivery proves the dispatcher had its turn.
	execDB(t, dir, th, "ALTER TABLE workers RENAME COLUMN grp TO grp_away")
	polled(t, th.srv, 2)
	mail := sent(t, st, haBoss, store.Daemon, "held for the boss")
	marker := sent(t, st, notes, store.Daemon, "after the boss")
	eventuallyState(t, st, marker.ID, store.MessageDelivered)
	got := stateOf(t, st, mail.ID)
	assert.Equal(t, store.MessageQueued, got.State)
	assert.Zero(t, got.Attempts)
	assert.Empty(t, pr.to("w14:p1"))

	execDB(t, dir, th, "ALTER TABLE workers RENAME COLUMN grp_away TO grp")
	delivered := eventuallyState(t, st, mail.ID, store.MessageDelivered)
	assert.EqualValues(t, 1, delivered.Attempts)
	assert.Len(t, pr.to("w14:p1"), 1)
}
