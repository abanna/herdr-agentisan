package workforce_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

const (
	workerWait    = "Messages for %[1]s wait while the agent on its bound pane lacks that name."
	workerCommand = workerWait + " Only if you verify that this unnamed session belongs to %[1]s and the name is still free, replace <pane> with its current pane ID and run herdr agent rename <pane> %[1]s"
)

func checkWarnings(t *testing.T, v any, want ...string) {
	t.Helper()
	got, has := warningsOf(t, v)
	assert.Equal(t, want, got)
	assert.Equal(t, len(want) > 0, has)
}

func (f *fixture) checkMail(t *testing.T, id string, want ...string) {
	t.Helper()
	status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	checkWarnings(t, status, want...)
	sent, err := f.svc.Send(t.Context(), workforce.SendRequest{CallerPane: f.boss, To: id, Body: "hello"})
	require.NoError(t, err)
	checkWarnings(t, sent, want...)
	assert.Equal(t, store.MessageQueued, sent.State)
	m, err := f.st.Message(t.Context(), sent.ID)
	require.NoError(t, err)
	assert.Equal(t, store.Address{Kind: store.KindWorker, ID: id}, m.To)
	assert.Equal(t, store.MessageQueued, m.State)
	assert.Equal(t, "hello", m.Body)
	assert.NotContains(t, f.h.methods(), "agent.rename")
}

func TestSendAndStatusWarnWhenAWorkerLosesItsName(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"codex", "claude"} {
		f := newFixture(t, teamConfig)
		w := f.workerAs(t, "ha-coder-7", "coder", kind)
		f.h.setPane(w.PaneID, func(p *fakePane) { p.name = "" })
		f.checkMail(t, w.ID, fmt.Sprintf(workerCommand, w.ID))
		f.h.setPane(w.PaneID, func(p *fakePane) { p.name = w.ID })
		f.h.addTab(f.ws, w.ID, kind, "idle") // ambiguity is a separate refusal
		f.checkMail(t, w.ID)
	}
}

// The agent may appear between pane.list and agent.list.
func TestWorkerNameWarningSeesAnAgentStartedBetweenLists(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.worker(t, "ha-coder-1", "coder")
	f.h.setPane(w.PaneID, func(p *fakePane) { p.agent, p.name = "", "" })
	f.h.onCall = func(method string) {
		switch method {
		case "pane.list":
			f.h.pane(w.PaneID).agent = ""
		case "agent.list":
			f.h.pane(w.PaneID).agent = "claude"
		}
	}
	f.checkMail(t, w.ID, fmt.Sprintf(workerCommand, w.ID))
}

func TestWorkerNameWarningWithholdsUnsafeRename(t *testing.T) {
	t.Parallel()
	const id = "ha-coder-7"
	for name, tc := range map[string]struct {
		id, name string
	}{
		"another worker":  {id, "ha-qa-1"},
		"boss":            {id, "ha-boss"},
		"other":           {id, "private"},
		"taken elsewhere": {id, ""},
		"too long":        {"ha-" + strings.Repeat("x", 28) + "-1", ""},
		"not a worker":    {"other-boss", ""},
		"unsafe prefix":   {"a$(date)-coder-7", ""},
		"unsafe group":    {"ha-coder;ls-7", ""},
		"unsafe suffix":   {"ha-coder-7|cat", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			w := f.worker(t, tc.id, "coder")
			f.h.setPane(w.PaneID, func(p *fakePane) { p.name = tc.name })
			if name == "taken elsewhere" {
				f.h.addTab(f.h.addWorkspace("elsewhere"), id, "claude", "idle")
			}
			f.checkMail(t, tc.id, fmt.Sprintf(workerWait, tc.id))
		})
	}
}

func TestWorkerNameWarningFollowsTheBinding(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.worker(t, "ha-coder-7", "coder")
	f.h.setPane(w.PaneID, func(p *fakePane) { p.name, p.id = "", "w99:p3" })
	f.exec(t, "UPDATE workers SET status = 'starting', provider = 'codex'")
	f.checkMail(t, w.ID)
	f.exec(t, "UPDATE workers SET status = 'active'")
	f.bindRow(t, "ha-coder-8", "coder", "w99:p3") // loses the terminal
	f.checkMail(t, w.ID, fmt.Sprintf(workerCommand, w.ID))
	f.h.setPane("w99:p3", func(p *fakePane) { p.agent = "" })
	f.checkMail(t, w.ID)
	f.h.setPane("w99:p3", func(p *fakePane) { p.agent, p.id, p.terminal = "claude", w.PaneID, "reissued" })
	f.checkMail(t, w.ID)
	f.exec(t, "UPDATE workers SET terminal_id = ''")
	f.checkMail(t, w.ID)
	f.exec(t, "UPDATE workers SET terminal_id = 'reissued', status = 'lost'")
	f.checkMail(t, w.ID)
	f.exec(t, "UPDATE workers SET status = 'active'")
	_, err := f.st.BeginHandoff(t.Context(), w.ID, "w10:p98", "term_next", time.Now())
	require.NoError(t, err)
	f.checkMail(t, w.ID)
}

func TestWorkerNameWarningsStayWithTheRecipient(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	a := f.worker(t, "ha-coder-1", "coder")
	b := f.worker(t, "ha-coder-2", "coder")
	other := f.worker(t, "zz-coder-1", "coder")
	f.moveProject(t, other.ID, "other")
	for _, w := range []worker{a, b, other} {
		f.h.setPane(w.PaneID, func(p *fakePane) { p.name = "" })
	}
	status, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	checkWarnings(t, status, fmt.Sprintf(workerCommand, a.ID), fmt.Sprintf(workerCommand, b.ID))
	send := func(to string, want ...string) {
		t.Helper()
		sent, err := f.svc.Send(t.Context(), workforce.SendRequest{CallerPane: a.PaneID, To: to, Body: "hello"})
		require.NoError(t, err)
		checkWarnings(t, sent, want...)
	}
	send("boss")
	send(b.ID, fmt.Sprintf(workerCommand, b.ID))
	send(other.ID, fmt.Sprintf(workerCommand, other.ID))
	// The store reads the recipient again at enqueue, after the op read its rows.
	f.svc.Now = func() time.Time {
		f.exec(t, "UPDATE workers SET generation = generation + 1 WHERE logical_id = ?", b.ID)
		f.moveProject(t, other.ID, "changed")
		return time.Now()
	}
	send(b.ID)
	f.svc.Now = func() time.Time {
		f.moveProject(t, other.ID, "other")
		return time.Now()
	}
	send(other.ID)
}

// The two lists can straddle an exit, a move or pane ID reuse. Neither an
// old kind nor a name on the new terminal confirms an agent on the binding.
func TestWorkerNameWarningRequiresTheSamePaneAndTerminal(t *testing.T) {
	t.Parallel()
	const id = "ha-coder-7"
	for name, tc := range map[string]struct {
		before string
		after  func(*fakePane)
	}{
		"exit":                    {"claude", func(p *fakePane) { p.agent = "" }},
		"named move":              {"claude", func(p *fakePane) { p.id, p.name = "w99:p9", id }},
		"move with private name":  {"claude", func(p *fakePane) { p.id, p.name = "w99:p9", "private" }},
		"reissued":                {"claude", func(p *fakePane) { p.terminal = "term_new" }},
		"shell now another agent": {"", func(p *fakePane) { p.terminal, p.agent, p.name = "term_new", "codex", "other" }},
		"shell moved":             {"", func(p *fakePane) { p.id, p.agent = "w99:p9", "codex" }},
		"shell reissued":          {"", func(p *fakePane) { p.terminal, p.agent = "term_new", "codex" }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			w := f.worker(t, id, "coder")
			p := f.h.pane(w.PaneID)
			terminal := p.terminal
			f.h.onCall = func(method string) {
				switch method {
				case "pane.list":
					p.id, p.terminal, p.agent, p.name = w.PaneID, terminal, tc.before, ""
				case "agent.list":
					tc.after(p)
				}
			}
			f.checkMail(t, w.ID)
		})
	}
}

func TestWorkerNameWarningOutsideTeamReadsEachListOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	const id = "ha-coder-7"
	pane := f.h.addTab(f.h.addWorkspace("elsewhere"), "notes", "claude", "idle")
	f.bindRow(t, id, "coder", pane)
	f.h.setPane(pane, func(p *fakePane) { p.name = "" })
	f.checkMail(t, id, fmt.Sprintf(workerCommand, id))
	lists := []string{"pane.list", "workspace.list", "tab.list", "agent.list"}
	assert.Equal(t, append(lists, lists...), f.h.methods())
}
