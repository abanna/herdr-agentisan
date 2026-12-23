package report_test

import (
	"encoding/json"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/report"
)

// seqHerdr is a herdr with one pane that keeps its tokens and, as herdr does,
// answers ok to a report whose seq is not higher than its source's last but
// applies nothing. hold, when set, runs before each request is answered.
type seqHerdr struct {
	mu     sync.Mutex
	tokens map[string]string
	last   map[string]uint64
	hold   func(herdrtest.Request)
}

func (h *seqHerdr) answer(r herdrtest.Request) herdrtest.Reply {
	if h.hold != nil {
		h.hold(r)
	}
	if r.Method == reportM {
		var p modeParams
		_ = json.Unmarshal(r.Params, &p)
		h.mu.Lock()
		defer h.mu.Unlock()
		if p.Seq == 0 || p.Seq > h.last[p.Source] {
			h.last[p.Source] = max(p.Seq, h.last[p.Source])
			maps.Copy(h.tokens, p.Tokens)
		}
	}
	return fakeHerdr([]fakePane{{id: "w15:p4", shell: 600, pgid: 900, fg: []uint32{5000, 900}}})(r)
}

// token is the value the pane carries under key, less the time after an "@".
func (h *seqHerdr) token(key string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, _, _ := strings.Cut(h.tokens[key], "@")
	return v
}

// hookStarted runs the turn hook of a Claude whose process started at start and
// read its clock ms milliseconds after reportedAt.
func hookStarted(t *testing.T, sock string, start uint64, ms int, payload string) error {
	t.Helper()
	procs := oursProcs()
	procs[5000] = report.Stat{PPID: 4999, Start: start}
	l := report.ReadLineage(5000, newProcTable(procs).stat).WithCmdline(argv(claudeArgv))
	_, err := report.Turn(t.Context(), herdr.Client{SocketPath: sock}, report.Pane{
		SocketPath: sock, PaneID: "w15:p4", Lineage: l,
		Now: func() time.Time { return reportedAt().Add(time.Duration(ms) * time.Millisecond) },
	}, strings.NewReader(payload))
	return err
}

// TestAnOlderHooksModeNeverReplacesANewer (#280): the hook that started first
// loses to the one after it, wherever it stalls: at a herdr call, or before it
// does anything at all, its clock unread.
func TestAnOlderHooksModeNeverReplacesANewer(t *testing.T) {
	t.Parallel()
	older := withMode(`"plan"`, "item: NERD-2")
	newer := strings.Replace(claudePrompt("go on"), `"default"`, `"acceptEdits"`, 1)

	t.Run("stalled at a herdr call", func(t *testing.T) {
		t.Parallel()
		arrived, release := make(chan struct{}), make(chan struct{})
		var held atomic.Bool
		h := &seqHerdr{tokens: map[string]string{}, last: map[string]uint64{}, hold: func(r herdrtest.Request) {
			if r.Method == process && held.CompareAndSwap(false, true) {
				close(arrived)
				<-release
			}
		}}
		srv := herdrtest.Start(t, h.answer)
		done := make(chan error, 1)
		go func() { done <- hookStarted(t, srv.Path, 900, 0, older) }()
		<-arrived
		err := hookStarted(t, srv.Path, 901, 20, newer)
		close(release)
		require.NoError(t, err)
		require.NoError(t, <-done)
		assert.Equal(t, "acceptEdits", h.token("mode"))
	})
	t.Run("stalled before it reads its clock", func(t *testing.T) {
		t.Parallel()
		h := &seqHerdr{tokens: map[string]string{}, last: map[string]uint64{}}
		srv := herdrtest.Start(t, h.answer)
		require.NoError(t, hookStarted(t, srv.Path, 901, 20, newer))
		require.NoError(t, hookStarted(t, srv.Path, 900, 40, older))
		assert.Equal(t, "acceptEdits", h.token("mode"))
		assert.Equal(t, "NERD-2", h.token("item"), "the late hook loses its mode only")
	})
	t.Run("in order", func(t *testing.T) {
		t.Parallel()
		h := &seqHerdr{tokens: map[string]string{}, last: map[string]uint64{}}
		srv := herdrtest.Start(t, h.answer)
		require.NoError(t, hookStarted(t, srv.Path, 900, 0, older))
		require.NoError(t, hookStarted(t, srv.Path, 901, 20, newer))
		assert.Equal(t, "acceptEdits", h.token("mode"))
	})
}

// TestAFailedModeCostsTheTurnNothingElse (#280): herdr refuses the mode's
// report; the stage still lands, and the failure is still returned.
func TestAFailedModeCostsTheTurnNothingElse(t *testing.T) {
	t.Parallel()
	h := &seqHerdr{tokens: map[string]string{}, last: map[string]uint64{}}
	srv := herdrtest.Start(t, func(r herdrtest.Request) herdrtest.Reply {
		if r.Method == reportM && strings.Contains(string(r.Params), `"mode"`) {
			return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "metadata_token_limit", Message: "full"}}
		}
		return h.answer(r)
	})
	err := hookStarted(t, srv.Path, 900, 0, claudeStop("BOSS: done"))
	require.ErrorContains(t, err, "report mode to w15:p4")
	assert.Equal(t, "done", h.token("stage"))
	require.ErrorContains(t, hookStarted(t, srv.Path, 901, 20, claudeStop("no line")), "report mode to w15:p4", "with nothing else to send")
}

// TestAModeLandsWhenTheItemsCheckFails (#280): herdr refuses the list a new
// item is checked against; the mode has gone out before it.
func TestAModeLandsWhenTheItemsCheckFails(t *testing.T) {
	t.Parallel()
	h := &seqHerdr{tokens: map[string]string{}, last: map[string]uint64{}}
	srv := herdrtest.Start(t, func(r herdrtest.Request) herdrtest.Reply {
		if r.Method == list {
			return herdrtest.Reply{Error: &herdrtest.ErrorBody{Code: "busy", Message: "try later"}}
		}
		return h.answer(r)
	})
	require.ErrorIs(t, hookStarted(t, srv.Path, 900, 0, claudePrompt("item: NERD-2")), herdr.ErrAPI)
	assert.Equal(t, "default", h.token("mode"))
}

// TestAHookThatCannotReadItselfReportsNothing (#280): a lineage that could not
// read even the hook's own process has no start to order a mode by. It places
// the hook in no pane, so nothing is reported.
func TestAHookThatCannotReadItselfReportsNothing(t *testing.T) {
	t.Parallel()
	unread := report.ReadLineage(5000, newProcTable(nil).stat).WithCmdline(argv(claudeArgv))
	require.Empty(t, unread.Procs)
	got, err := turnTokens(t, unread, claudeStop("BOSS: done"))
	require.ErrorIs(t, err, report.ErrPaneUnresolved)
	assert.Nil(t, got)
}
