package workforce_test

import (
	"encoding/json"
	"fmt"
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
		return fmt.Sprintf("ha-boss has no agent name, so nothing reaches it: %d messages wait for it. Run: herdr agent rename %s ha-boss", n, f.boss)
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
