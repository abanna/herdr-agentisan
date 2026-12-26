package workforce_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// warningsOf is the warnings key of v as JSON, and whether it is there.
func warningsOf(t *testing.T, v any) (out []string, has bool) {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var keys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &keys))
	if w, ok := keys["warnings"]; ok {
		require.NoError(t, json.Unmarshal(w, &out))
	}
	return out, keys["warnings"] != nil
}

// TestEveryBossCommandWarnsOfAnUnnamedBoss is #216: status, spawn, up and a
// send to a boss with no agent name each say so, with the count held and
// the rename, and stop once the name is back.
func TestEveryBossCommandWarnsOfAnUnnamedBoss(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
	want := func(n int) string {
		return fmt.Sprintf("ha-boss has no agent name, so nothing reaches it: %d messages wait for it. Run: herdr agent rename <the boss's pane> ha-boss", n)
	}
	for _, body := range []string{"one", "two"} {
		_, err := f.st.Send(t.Context(), store.Address{Kind: store.KindBoss, ID: "ha-boss"}, store.Address{Kind: store.KindPane, ID: "term_elsewhere"}, body, time.Now())
		require.NoError(t, err)
	}
	status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	got, _ := warningsOf(t, status)
	assert.Equal(t, []string{want(2)}, got, "status")
	spawned, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	got, _ = warningsOf(t, spawned)
	assert.Contains(t, got, want(2), "spawn")
	up, err := f.svc.Up(t.Context(), workforce.UpRequest{})
	require.NoError(t, err)
	got, _ = warningsOf(t, up)
	assert.Contains(t, got, want(2), "up")
	send := workforce.SendRequest{To: "boss", Body: "three", CallerPane: spawned.Workers[0].PaneID}
	sent, err := f.svc.Send(t.Context(), send)
	require.NoError(t, err)
	got, _ = warningsOf(t, sent)
	assert.Equal(t, []string{want(3)}, got, "send counts the message it queued")

	f.h.setPane(f.boss, func(p *fakePane) { p.name = "ha-boss" })
	status, err = f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	sent, err = f.svc.Send(t.Context(), send)
	require.NoError(t, err)
	for name, res := range map[string]any{"status": status, "send": sent} {
		_, has := warningsOf(t, res)
		assert.False(t, has, "a named boss: no warnings in %s", name)
	}
}

// TestUnnamedBossWithTwoAgentsNamesNoPane: with two unnamed agents in the
// boss place, detected or known by name only, the warning never guesses
// which one to name.
func TestUnnamedBossWithTwoAgentsNamesNoPane(t *testing.T) {
	t.Parallel()
	for name, second := range map[string]func(*fakePane){
		"two detected agents":             func(p *fakePane) { p.name = "" },
		"one detected, one known by name": func(p *fakePane) { p.name, p.agent = "ha-boss-next", "" },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
			f.h.setPane(f.h.addPane(f.boss, "claude", "idle"), second)
			status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.NoError(t, err)
			got, _ := warningsOf(t, status)
			assert.Equal(t, []string{"ha-boss has no agent name, so nothing reaches it: 0 messages wait for it. Run: herdr agent rename <the boss's pane> ha-boss"}, got)
		})
	}
}

// TestUnnamedBossNeverNamesABoundWorker: a worker bound in the boss place
// is no agent of the boss's, so with the boss gone nothing is warned.
func TestUnnamedBossNeverNamesABoundWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.setPane(f.boss, func(p *fakePane) { p.name, p.agent = "", "" })
	worker := f.h.addPane(f.boss, "claude", "idle")
	f.h.setPane(worker, func(p *fakePane) { p.name = "ha-coder-7" })
	f.bindRow(t, "ha-coder-7", "coder", worker)
	sent, err := f.svc.Send(t.Context(), workforce.SendRequest{To: "boss", Body: "hello", CallerPane: worker})
	require.NoError(t, err)
	got, has := warningsOf(t, sent)
	assert.False(t, has, "warnings: %v", got)
}

// TestUnnamedBossNeverNamesAPaneBearingAnotherName: with the boss gone, an
// agent in its place bearing another name, a leftover or another team's
// boss, still leaves the boss warned, and its pane is not named.
func TestUnnamedBossNeverNamesAPaneBearingAnotherName(t *testing.T) {
	t.Parallel()
	for name, agent := range map[string]string{
		"a leftover with no live row":    "ha-coder-8",
		"another team's boss moved here": "as-boss",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.h.setPane(f.boss, func(p *fakePane) { p.name, p.agent = "", "" })
			f.h.setPane(f.h.addPane(f.boss, "claude", "idle"), func(p *fakePane) { p.name = agent })
			status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.NoError(t, err)
			got, _ := warningsOf(t, status)
			assert.Equal(t, []string{"ha-boss has no agent name, so nothing reaches it: 0 messages wait for it. Run: herdr agent rename <the boss's pane> ha-boss"}, got)
		})
	}
}

// TestUnnamedBossNeverNamesAPane: the rename names no pane, one agent in
// the boss place included, since nothing the daemon holds tells the boss's
// pane from a worker's left there (three P1s of one kind).
func TestUnnamedBossNeverNamesAPane(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		boss, other string // the boss's agent, the other pane's agent name
		row         string // "bound", "lost" or none
	}{
		"an unnamed boss alone":                 {"claude", "", ""},
		"the boss beside a bound worker":        {"claude", "ha-coder-7", "bound"},
		"a resumed worker named, the boss gone": {"", "ha-coder-7", "lost"},
		"a resumed worker unnamed, boss gone":   {"", "", "lost"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.h.setPane(f.boss, func(p *fakePane) { p.name, p.agent = "", tc.boss })
			if tc.row != "" {
				other := f.h.addPane(f.boss, "claude", "idle")
				f.h.setPane(other, func(p *fakePane) { p.name = tc.other })
				f.bindRow(t, "ha-coder-7", "coder", other)
				if tc.row == "lost" {
					f.markLost(t, "ha-coder-7")
				}
			}
			status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.NoError(t, err)
			got, _ := warningsOf(t, status)
			assert.Equal(t, []string{fmt.Sprintf("ha-boss has no agent name, so nothing reaches it: %d messages wait for it. Run: herdr agent rename <the boss's pane> ha-boss", 0)}, got)
		})
	}
}

// TestUnnamedBossSaysTheCount: the held count reads as English, one
// message included, in both texts, and one the store cannot read is said as
// unknown, never as a number.
func TestUnnamedBossSaysTheCount(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		delivery          notice.Delivery
		name, agent, want string // want: %s for the boss's pane
		unreadable        bool
	}{
		"one held, unnamed":             {notice.DeliverTyped, "", "claude", "ha-boss has no agent name, so nothing reaches it: 1 message waits for it. Run: herdr agent rename <the boss's pane> ha-boss", false},
		"one held, named with no agent": {notice.DeliverHeld, "ha-boss", "", "ha-boss is named on pane %s, but herdr detects no agent there, so nothing reaches it: 1 message waits until its agent is seen.", false},
		"a count the store cannot read": {notice.DeliverTyped, "", "claude", "ha-boss has no agent name, so nothing reaches it: an unknown number of messages wait for it. Run: herdr agent rename <the boss's pane> ha-boss", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.svc.Delivery = func(string) notice.Delivery { return tc.delivery }
			f.h.setPane(f.boss, func(p *fakePane) { p.name, p.agent = tc.name, tc.agent })
			_, err := f.st.Send(t.Context(), store.Address{Kind: store.KindBoss, ID: "ha-boss"}, store.Address{Kind: store.KindPane, ID: "term_elsewhere"}, "one", time.Now())
			require.NoError(t, err)
			if tc.unreadable {
				f.exec(t, "DROP TABLE board_marks") // BoardPending reads it; status does not
			}
			status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.NoError(t, err)
			got, _ := warningsOf(t, status)
			assert.Equal(t, []string{strings.ReplaceAll(tc.want, "%s", f.boss)}, got)
		})
	}
}

// TestSendWarnsOfTheRecipientsBoss: with two teams, a send warns of the boss
// it is to, never of the other team's.
func TestSendWarnsOfTheRecipientsBoss(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sendConfig)
	f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
	asBoss := f.h.addTab(f.h.addWorkspace("assay"), "as-boss", "claude", "idle")
	f.h.setPane(asBoss, func(p *fakePane) { p.name = "as-boss" })
	toThem, err := f.svc.Send(t.Context(), workforce.SendRequest{To: "as-boss", Body: "hi", CallerPane: f.boss})
	require.NoError(t, err)
	_, has := warningsOf(t, toThem)
	assert.False(t, has, "a named boss: no warnings, whatever the sender's own boss")
	toUs, err := f.svc.Send(t.Context(), workforce.SendRequest{To: "ha-boss", Body: "hi", CallerPane: asBoss})
	require.NoError(t, err)
	got, _ := warningsOf(t, toUs)
	assert.Equal(t, []string{"ha-boss has no agent name, so nothing reaches it: 1 message waits for it. Run: herdr agent rename <the boss's pane> ha-boss"}, got)
}

// TestBossUnnamedFollowsTheDaemonsDelivery: the warning follows the delivery
// the daemon decides (A74): none while it posts to the board, and on a held
// board team until a pane named the boss's shows an agent, as remember needs.
func TestBossUnnamedFollowsTheDaemonsDelivery(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		delivery    notice.Delivery
		name, agent string
		want        string // with %s for the boss's pane; empty: no warnings
	}{
		"board, unnamed: posted":           {notice.DeliverBoard, "", "claude", ""},
		"held, named with no agent":        {notice.DeliverHeld, "ha-boss", "", "ha-boss is named on pane %s, but herdr detects no agent there, so nothing reaches it: 0 messages wait until its agent is seen."},
		"held, a named Claude: posts next": {notice.DeliverHeld, "ha-boss", "claude", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.svc.Delivery = func(string) notice.Delivery { return tc.delivery }
			f.h.setPane(f.boss, func(p *fakePane) { p.name, p.agent = tc.name, tc.agent })
			status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.NoError(t, err)
			got, has := warningsOf(t, status)
			if tc.want == "" {
				assert.False(t, has, "warnings: %v", got)
				return
			}
			assert.Equal(t, []string{fmt.Sprintf(tc.want, f.boss)}, got)
		})
	}
}

// TestBossCommandsWarnOnceOrNotAtAll (#216, the check of 171ca01): each of
// status, spawn, up and a send to the boss carries the unnamed-boss warning
// exactly once, with the held count, on a held board team whose boss was
// never seen as on a typed one; and none of them warns when the boss place
// runs only a shell, with no agent to rename (G1).
func TestBossCommandsWarnOnceOrNotAtAll(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		delivery notice.Delivery
		shell    bool
	}{
		"held, an unnamed agent": {delivery: notice.DeliverHeld},
		"typed, only a shell":    {delivery: notice.DeliverTyped, shell: true},
		"held, only a shell":     {delivery: notice.DeliverHeld, shell: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.svc.Delivery = func(string) notice.Delivery { return tc.delivery }
			f.h.setPane(f.boss, func(p *fakePane) {
				p.name = ""
				if tc.shell {
					p.agent = ""
				}
			})
			for _, body := range []string{"one", "two"} {
				_, err := f.st.Send(t.Context(), store.Address{Kind: store.KindBoss, ID: "ha-boss"}, store.Address{Kind: store.KindPane, ID: "term_elsewhere"}, body, time.Now())
				require.NoError(t, err)
			}
			bossWarnings := func(res any) []string {
				all, _ := warningsOf(t, res)
				var out []string
				for _, w := range all {
					if strings.HasPrefix(w, "ha-boss ") {
						out = append(out, w)
					}
				}
				return out
			}
			want := func(n int) []string {
				if tc.shell {
					return nil
				}
				return []string{fmt.Sprintf("ha-boss has no agent name, so nothing reaches it: %d messages wait for it. Run: herdr agent rename <the boss's pane> ha-boss", n)}
			}
			status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.NoError(t, err)
			assert.Equal(t, want(2), bossWarnings(status), "status")
			spawned, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
			require.NoError(t, err)
			assert.Equal(t, want(2), bossWarnings(spawned), "spawn")
			up, err := f.svc.Up(t.Context(), workforce.UpRequest{})
			require.NoError(t, err)
			assert.Equal(t, want(2), bossWarnings(up), "up")
			sent, err := f.svc.Send(t.Context(), workforce.SendRequest{To: "boss", Body: "three", CallerPane: spawned.Workers[0].PaneID})
			require.NoError(t, err)
			assert.Equal(t, want(3), bossWarnings(sent), "send counts the message it queued")
		})
	}
}

// TestTheBosssNameOnALiveWorkersPaneIsWarned (#264): mail for the boss waits
// while a live worker's row binds the pane that bears its name, so status
// and send name the pane, the worker and the count. Where the mail is posted
// they say that the boss cannot read there, with no count. A boss that
// has the name on a pane of its own needs no boss warning. Status also
// warns separately when the bound worker lacks its own name.
func TestTheBosssNameOnALiveWorkersPaneIsWarned(t *testing.T) {
	t.Parallel()
	const want = "ha-boss is on pane %s, which belongs to the live worker ha-coder-7, so nothing reaches the boss: %s. Remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name."
	for name, tc := range map[string]struct {
		delivery notice.Delivery
		agent    string
		lost     bool
		own      bool // the boss has the name on a pane of its own too
		warns    bool
	}{
		"typed":                    {delivery: notice.DeliverTyped, agent: "claude", warns: true},
		"held, its agent detected": {delivery: notice.DeliverHeld, agent: "claude", warns: true},
		"held, no agent detected":  {delivery: notice.DeliverHeld, warns: true},
		"board: posted":            {delivery: notice.DeliverBoard, agent: "claude", warns: true},
		"board: a boss of its own": {delivery: notice.DeliverBoard, agent: "claude", own: true},
		"board: the row is lost":   {delivery: notice.DeliverBoard, agent: "claude", lost: true},
		"typed, the row is lost":   {delivery: notice.DeliverTyped, agent: "claude", lost: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.svc.Delivery = func(string) notice.Delivery { return tc.delivery }
			f.h.setPane(f.boss, func(p *fakePane) { p.name, p.agent = "ha-boss", tc.agent })
			f.bindRow(t, "ha-coder-7", "coder", f.boss)
			if tc.lost {
				f.markLost(t, "ha-coder-7")
			}
			if tc.own {
				f.h.setPane(f.h.addPane(f.boss, "claude", "idle"), func(p *fakePane) { p.name = "ha-boss" })
			}
			worker := f.h.addPane(f.boss, "claude", "idle")
			f.h.setPane(worker, func(p *fakePane) { p.name = "ha-coder-8" })
			f.bindRow(t, "ha-coder-8", "coder", worker)
			for i, count := range []string{"1 message waits", "2 messages wait"} {
				sent, err := f.svc.Send(t.Context(), workforce.SendRequest{To: "boss", Body: "one", CallerPane: worker})
				require.NoError(t, err)
				status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
				require.NoError(t, err)
				got, has := warningsOf(t, sent)
				all := got
				if !tc.lost {
					all = append(all, fmt.Sprintf(workerWait, "ha-coder-7"))
				}
				checkWarnings(t, status, all...)
				if !tc.warns {
					assert.False(t, has, "warnings: %v", got)
					continue
				}
				if tc.delivery == notice.DeliverBoard {
					assert.Equal(t, []string{"ha-boss is on pane " + f.boss + ", which belongs to the live worker ha-coder-7, so board commands there are refused for the boss. The boss's messages are posted on the board. Remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name."}, got)
					continue
				}
				assert.Equal(t, []string{fmt.Sprintf(want, f.boss, count)}, got, "message %d", i+1)
			}
		})
	}
}

// TestAPossibleWorkersPaneIsWarned (#370): while the poll holds the boss's mail
// because the pane that bears its name may be a live worker's, send and status
// name the pane and the count. Where the mail is posted they say so, with no
// count, however the daemon came to remember the boss's agent.
func TestAPossibleWorkersPaneIsWarned(t *testing.T) {
	t.Parallel()
	const (
		held   = "ha-boss is on pane %s, which may still belong to a live worker, so nothing reaches the boss: %s. If this lasts, remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name."
		posted = "ha-boss is on pane %s, which may still belong to a live worker, so board commands there are refused for the boss. The boss's messages are posted on the board. If this lasts, remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name."
	)
	for name, tc := range map[string]struct {
		delivery notice.Delivery
		agent    string
		posted   bool
		other    bool // the mark is on another pane
	}{
		"typed":                          {delivery: notice.DeliverTyped, agent: "claude"},
		"board, remembered Codex: typed": {delivery: notice.DeliverTyped, agent: "codex"},
		"board, never seen: held":        {delivery: notice.DeliverHeld, agent: "claude"},
		"held, no agent detected":        {delivery: notice.DeliverHeld},
		"board, remembered Claude":       {delivery: notice.DeliverBoard, agent: "codex", posted: true},
		"typed, another pane's mark":     {delivery: notice.DeliverTyped, agent: "claude", other: true},
		"board, another pane's mark":     {delivery: notice.DeliverBoard, agent: "claude", other: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.svc.Delivery = func(string) notice.Delivery { return tc.delivery }
			f.svc.MaybeWorker = func(pane string) bool { return (pane == f.boss) != tc.other }
			f.h.setPane(f.boss, func(p *fakePane) { p.name, p.agent = "ha-boss", tc.agent })
			worker := f.h.addPane(f.boss, "claude", "idle")
			f.h.setPane(worker, func(p *fakePane) { p.name = "ha-coder-8" })
			f.bindRow(t, "ha-coder-8", "coder", worker)
			for _, count := range []string{"1 message waits", "2 messages wait"} {
				sent, err := f.svc.Send(t.Context(), workforce.SendRequest{To: "boss", Body: "one", CallerPane: worker})
				require.NoError(t, err)
				status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
				require.NoError(t, err)
				var want []string
				switch {
				case tc.other:
				case tc.posted:
					want = []string{fmt.Sprintf(posted, f.boss)}
				default:
					want = []string{fmt.Sprintf(held, f.boss, count)}
				}
				got, _ := warningsOf(t, sent)
				assert.Equal(t, want, got, "send")
				got, _ = warningsOf(t, status)
				assert.Equal(t, want, got, "status")
			}
		})
	}
}
