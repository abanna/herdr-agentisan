package daemon_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/store"
)

func TestNameLossNotifiesBoss(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"typed", "board"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			th, p, dir := haTeam(t)
			st := stateStore(t, dir, th)
			set := func(name string) {
				boss, worker := named("w14:p1", haBoss.ID), named("w14:p2", name)
				boss["terminal_id"], worker["terminal_id"] = "term_w14:p1", "term_w14:p2"
				th.setAgents(boss, worker)
			}
			set(coder.ID)
			cfg := haConfig(t, "[notices]\nskip = [\"started\"]\ngap = 0\ndelivery = \""+mode+"\"\n")
			serving(t, teamOpts(t, dir, th, cfg), th.fakeHerdr)
			polled(t, th.srv, 2)
			set("")
			polled(t, th.srv, 3)
			th.failAgents(true)
			polled(t, th.srv, 2)
			th.failAgents(false)
			m := sent(t, st, coder, haBoss, "private task")
			polled(t, th.srv, 5)
			held := stateOf(t, st, m.ID)
			require.Equal(t, store.MessageQueued, held.State)
			require.Zero(t, held.Attempts)
			require.Empty(t, p.to("w14:p2"))
			for _, req := range th.srv.Requests() {
				require.NotEqual(t, "agent.rename", req.Method)
			}
			posts := boardOf(t, st, "ha")
			var line string
			if mode == "typed" {
				require.Empty(t, posts)
				require.Len(t, p.to("w14:p1"), 1)
				line = p.to("w14:p1")[0].Text
			} else {
				require.Empty(t, p.all())
				require.Len(t, posts, 1)
				line = posts[0].Body
			}
			require.Equal(t, 1, strings.Count(line, "herdr agent rename w14:p2 ha-coder-1"))
			first, _, ok := strings.Cut(line, "herdr agent rename")
			require.True(t, ok)
			_, warning, ok := strings.Cut(first, "herdr pane read w14:p2 --source visible")
			require.True(t, ok)
			require.Contains(t, warning, "would get ha-coder-1")
			require.Contains(t, warning, "verify")
			require.Contains(t, warning, "no other agent")
			require.NotContains(t, line, m.Body)
			set(coder.ID)
			eventuallyState(t, st, m.ID, store.MessageDelivered)
			polled(t, th.srv, 2)
			require.Equal(t, []typed{{Target: coder.ID, Pane: "w14:p2", Text: "[msg " + m.ID + " from ha-boss] private task"}}, p.to("w14:p2"))
		})
	}
}
