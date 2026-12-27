package workforce_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// TestASessionBesideTheBossDoesNotSendAsTheBoss (#365): while another pane of
// the boss's tab has the boss's name, an agent beside it, under any name or
// none, sends nothing and reads no message's status; a shell there gets the
// same refusal. The agent can send once the name is its own.
func TestASessionBesideTheBossDoesNotSendAsTheBoss(t *testing.T) {
	t.Parallel()
	for name, own := range map[string]string{"named next": "ha-boss-next", "another name": "successor", "no name": ""} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, sendConfig)
			coder := f.worker(t, "ha-coder-1", "coder")
			beside, shell := f.h.addPane(f.boss, "claude", "idle"), f.h.addPane(f.boss, "", "")
			f.h.setPane(f.boss, func(p *fakePane) { p.name = "ha-boss" })
			f.h.setPane(beside, func(p *fakePane) { p.name = own })
			send := func(pane string) (workforce.SendResult, error) {
				return f.svc.Send(t.Context(), workforce.SendRequest{To: coder.ID, Body: "hi", CallerPane: pane})
			}
			status := func(id, caller string) error {
				_, err := f.svc.MessageStatus(t.Context(), id, func([]herdr.PaneInfo) (string, error) { return caller, nil })
				return err
			}
			m, err := send(f.boss)
			require.NoError(t, err)
			assert.Equal(t, store.KindBoss, m.From.Kind)
			for _, pane := range []string{beside, shell} {
				_, sendErr := send(pane)
				for _, refusal := range []error{sendErr, status(m.ID, pane)} {
					require.ErrorIs(t, refusal, workforce.ErrUnknownSender)
					assert.ErrorContains(t, refusal, `another session holds "ha-boss" in pane "`+f.boss+`"`)
					assert.NotContains(t, refusal.Error(), "\n")
				}
			}
			f.h.fail["agent.list"] = "busy"
			_, err = send(beside)
			require.ErrorIs(t, err, workforce.ErrHerdr)
			delete(f.h.fail, "agent.list")

			f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
			_, err = send(beside)
			require.ErrorIs(t, err, workforce.ErrUnknownSender, "neither agent has the name")
			_, err = send(shell)
			require.ErrorIs(t, err, workforce.ErrUnknownSender)
			assert.ErrorContains(t, err, `no unbound pane here holds "ha-boss"`)
			f.h.setPane(beside, func(p *fakePane) { p.name = "ha-boss" })
			m, err = send(beside)
			require.NoError(t, err)
			assert.Equal(t, workforce.Party{Kind: store.KindBoss, ID: "ha-boss"}, m.From)
			require.NoError(t, status(m.ID, beside))
		})
	}
}

// TestAWorkerWithTheBossesNameIsNoBossBeside (#365, #264): a live worker's
// pane in the boss's tab that has the boss's name takes nothing from the boss.
func TestAWorkerWithTheBossesNameIsNoBossBeside(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sendConfig)
	coder := f.worker(t, "ha-coder-1", "coder")
	worker := f.h.addPane(f.boss, "claude", "idle")
	f.bindRow(t, "ha-coder-7", "coder", worker)
	f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
	f.h.setPane(worker, func(p *fakePane) { p.name = "ha-boss" })
	m, err := f.svc.Send(t.Context(), workforce.SendRequest{To: coder.ID, Body: "hi", CallerPane: f.boss})
	require.NoError(t, err)
	assert.Equal(t, store.KindBoss, m.From.Kind)
}

// As in TestWorkerNameWarningSeesAnAgentStartedBetweenLists, an unnamed
// agent can appear after pane.list showed a shell.
func TestUnnamedSenderBesideTheBossBetweenLists(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sendConfig)
	coder := f.worker(t, "ha-coder-1", "coder")
	beside := f.h.addPane(f.boss, "", "")
	f.h.setPane(f.boss, func(p *fakePane) { p.name = "ha-boss" })
	f.h.onCall = func(method string) {
		if method == "agent.list" {
			f.h.pane(beside).agent = "claude"
		}
	}
	_, err := f.svc.Send(t.Context(), workforce.SendRequest{To: coder.ID, Body: "hi", CallerPane: beside})
	require.ErrorIs(t, err, workforce.ErrUnknownSender)
}

// pane.list can detect an unnamed agent that agent.list then omits.
func TestUnlistedSenderBesideTheBoss(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sendConfig)
	coder := f.worker(t, "ha-coder-1", "coder")
	beside := f.h.addPane(f.boss, "claude", "idle")
	f.h.setPane(f.boss, func(p *fakePane) { p.name = "ha-boss" })
	f.h.onCall = func(method string) {
		if method == "agent.list" {
			f.h.pane(beside).agent = ""
		}
	}
	_, err := f.svc.Send(t.Context(), workforce.SendRequest{To: coder.ID, Body: "hi", CallerPane: beside})
	require.ErrorIs(t, err, workforce.ErrUnknownSender)
}

// Both agents are unnamed. The caller was already running when pane.list
// showed a shell next to it, but agent.list now sees both agents.
func TestUnnamedNeighbourBesideTheBossBetweenLists(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"send", "message status"} {
		t.Run(op, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, sendConfig)
			coder := f.worker(t, "ha-coder-1", "coder")
			f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
			req := workforce.SendRequest{To: coder.ID, Body: "hi", CallerPane: f.boss}
			m, err := f.svc.Send(t.Context(), req)
			require.NoError(t, err)
			require.Equal(t, store.KindBoss, m.From.Kind)

			beside := f.h.addPane(f.boss, "", "")
			f.h.onCall = func(method string) {
				if method == "agent.list" {
					f.h.pane(beside).agent = "claude"
				}
			}
			if op == "send" {
				_, err = f.svc.Send(t.Context(), req)
			} else {
				_, err = f.svc.MessageStatus(t.Context(), m.ID, func([]herdr.PaneInfo) (string, error) { return f.boss, nil })
			}
			require.ErrorIs(t, err, workforce.ErrUnknownSender)
			assert.ErrorContains(t, err, `no unbound pane here holds "ha-boss"`)
		})
	}
}

// Even if neither list reports an agent beside an unnamed boss, no
// program in either pane gets to send or check the boss's sent messages.
func TestNoNameWithAShellSplit(t *testing.T) {
	t.Parallel()
	f := newFixture(t, sendConfig)
	coder := f.worker(t, "ha-coder-1", "coder")
	f.h.setPane(f.boss, func(p *fakePane) { p.name = "" })
	req := workforce.SendRequest{To: coder.ID, Body: "hi", CallerPane: f.boss}
	m, err := f.svc.Send(t.Context(), req)
	require.NoError(t, err)
	split := f.h.addPane(f.boss, "", "")
	const refusal = `no sender can be found: no unbound pane here holds "ha-boss". Run: herdr agent rename <the boss's pane> ha-boss`
	for _, pane := range []string{split, f.boss} {
		req.CallerPane = pane
		_, err = f.svc.Send(t.Context(), req)
		require.ErrorIs(t, err, workforce.ErrUnknownSender)
		assert.EqualError(t, err, refusal)
		_, err = f.svc.MessageStatus(t.Context(), m.ID, func([]herdr.PaneInfo) (string, error) { return pane, nil })
		require.ErrorIs(t, err, workforce.ErrUnknownSender)
		assert.EqualError(t, err, refusal)
	}
}
