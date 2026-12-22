package workforce_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/team"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

func TestWorkerCtxDoesNotGuessACaller(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.worker(t, "ha-coder-1", "coder")
	shell := f.h.addTab(f.ws, "ha-coder-2", "", "unknown")
	notes := f.h.addTab(f.ws, "notes", "claude", "idle")
	for pane, want := range map[string]error{
		"": workforce.ErrBadRequest, w.ID: workforce.ErrPaneChanged, "gone": workforce.ErrPaneChanged,
		f.boss: workforce.ErrNotAWorker, notes: workforce.ErrNotAWorker, shell: workforce.ErrNotAWorker,
	} {
		_, err := f.svc.WorkerCtx(t.Context(), pane)
		require.ErrorIs(t, err, want, pane)
	}
	_, err := f.svc.WorkerCtx(t.Context(), w.PaneID)
	require.ErrorIs(t, err, workforce.ErrConfig)
	f.h.mu.Lock()
	f.h.onCall = func(method string) {
		if method == "pane.get" {
			f.h.pane(w.PaneID).terminal = "term_changed"
		}
	}
	f.h.mu.Unlock()
	_, err = f.svc.WorkerCtx(t.Context(), w.PaneID)
	require.ErrorIs(t, err, workforce.ErrPaneChanged)
	f.h.setPane(w.PaneID, func(p *fakePane) { p.terminal = "" })
	_, err = f.svc.WorkerCtx(t.Context(), w.PaneID)
	require.ErrorIs(t, err, workforce.ErrPaneChanged)
	assert.Empty(t, f.h.params("pane.report_metadata"))
}

func TestWorkerCtxCodexCeiling(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.worker(t, "ha-coder-1", "coder")
	f.svc.Rotations.Default = settings.Thresholds{Project: []int{55, 65, 75}, TokenCeiling: 20000}
	for agent, want := range map[string]int{"codex": 3, "claude": 7} {
		f.h.setPane(w.PaneID, func(p *fakePane) {
			p.tokens = map[string]string{"ctx": "5", "ctx_at": "1", "ctx_window": "258400", "ctx_window_at": "1"}
			p.agent, p.name = agent, w.ID
		})
		got, err := f.svc.WorkerCtx(t.Context(), w.PaneID)
		require.NoError(t, err)
		assert.Equal(t, []int{want, want, want}, []int{got.Soft, got.Hard, got.Ceiling})
	}
}

func TestWorkerCtxMatchesWatchedCeiling(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.worker(t, "ha-coder-1", "coder")
	f.svc.Rotations.Default = settings.Thresholds{Project: []int{55, 65, 75}, TokenCeiling: 400000}
	for _, tc := range []struct {
		size, stamp, ctx string
		want             []int
	}{
		{"1000000", "1", "40", []int{40, 40, 40}},
		{"600000", "1", "55", []int{55, 65, 66}},
		{"1000000", "2", "40", []int{55, 65, 75}},
		{"1000000", "1", "", []int{55, 65, 75}},
		{"", "", "70", []int{55, 65, 75}},
	} {
		f.h.setPane(w.PaneID, func(p *fakePane) {
			p.tokens = map[string]string{"ctx": tc.ctx, "ctx_at": "1", "ctx_window": tc.size, "ctx_window_at": tc.stamp}
			p.agent, p.name = "claude", w.ID
		})
		got, err := f.svc.WorkerCtx(t.Context(), w.PaneID)
		require.NoError(t, err)
		assert.Equal(t, tc.want, []int{got.Soft, got.Hard, got.Ceiling})
	}
}

func TestWorkerCtxUnknownIsNotZero(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.worker(t, "ha-coder-1", "coder")
	now := time.Unix(1700000000, 0)
	f.svc.Now = func() time.Time { return now }
	f.svc.Rotations = settings.RotationSettings{Default: settings.Thresholds{Project: []int{45, 60, 80}}}
	// A start under this same pane ID on a different terminal cannot hide its zero.
	old := team.Worker{Pane: team.Pane{ID: w.PaneID, TerminalID: "term_old"}}
	f.svc.Starts = &team.StartClock{}
	f.svc.Starts.Observe(team.Model{Projects: []team.Project{{Boss: []team.Worker{old}}}}, map[string]time.Time{w.PaneID: now.Add(time.Second)})
	before, err := f.st.Workers(t.Context())
	require.NoError(t, err)
	stamp := report.FormatModelAt(now)
	zero, full, age := 0, 100, int64(0)
	for _, tc := range []struct {
		ctx, at, agent string
		want           *int
		age            *int64
	}{
		{"0", stamp, "claude", &zero, &age},
		{"100", "", "codex", &full, nil},
		{"100", "?", "codex", &full, nil},
		{"100", report.FormatModelAt(now.Add(time.Millisecond)), "codex", &full, nil},
		{"42%", stamp, "claude", nil, nil},
		{"", stamp, "claude", nil, nil},
		{"100", stamp, "", nil, nil},
	} {
		f.h.setPane(w.PaneID, func(p *fakePane) {
			p.tokens = map[string]string{"ctx": tc.ctx, "ctx_at": tc.at}
			p.agent, p.name = tc.agent, w.ID
		})
		got, err := f.svc.WorkerCtx(t.Context(), w.PaneID)
		require.NoError(t, err)
		assert.Equal(t, tc.want, got.Ctx)
		assert.Equal(t, tc.age, got.AgeS)
		assert.Equal(t, []int{45, 60, 80}, []int{got.Soft, got.Hard, got.Ceiling})
	}
	after, err := f.st.Workers(t.Context())
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Empty(t, f.h.params("pane.report_metadata"))
}
