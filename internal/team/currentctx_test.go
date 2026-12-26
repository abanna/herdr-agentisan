package team_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// stamped are a pane's tokens as a ctx report leaves them: ctx with its
// ctx_at (A61).
func stamped(ctx string, at time.Time) map[string]string {
	return map[string]string{report.CtxKey: ctx, report.CtxAtKey: report.FormatModelAt(at)}
}

// TestPaneReadsCtxAt: a pane carries its ctx_at only as the report writes
// it, and only while herdr detects an agent in it, as ctx (A27, A61).
func TestPaneReadsCtxAt(t *testing.T) {
	t.Parallel()
	_, got := modelPanes(
		inTeam(pane("wN:p1", "", "codex", "idle", stamped("70", modelAt)), "coder-1"),
		inTeam(pane("wN:p2", "", "", "unknown", stamped("70", modelAt)), "coder-1"),
		inTeam(pane("wN:p3", "", "codex", "idle", map[string]string{report.CtxKey: "70", report.CtxAtKey: "1761066000.5"}), "coder-1"),
		inTeam(pane("wN:p4", "", "codex", "idle", map[string]string{report.CtxKey: "70"}), "coder-1"),
	)
	assert.True(t, modelAt.Equal(got["wN:p1"].CtxAt))
	assert.Equal(t, "70", got["wN:p1"].Ctx)
	for id, why := range map[string]string{"wN:p2": "no agent in the pane", "wN:p3": "a ctx_at the report never writes", "wN:p4": "no ctx_at"} {
		assert.True(t, got[id].CtxAt.IsZero(), why)
	}
	assert.Equal(t, "70", got["wN:p4"].Ctx, "a ctx with no ctx_at is still read")
}

func TestWindowNeedsCurrentCtxStamp(t *testing.T) {
	t.Parallel()
	when := report.FormatModelAt(modelAt)
	for name, tc := range map[string]struct {
		agent, size, stamp, at string
		want                   int64
	}{
		"fresh":     {"codex", "258400", when, when, 258400},
		"shell":     {"", "258400", when, when, 0},
		"older":     {"claude", "1000000", "1", when, 0},
		"newer":     {"codex", "258400", when, "1", 0},
		"no stamp":  {"codex", "258400", "", "", 0},
		"bad stamp": {"codex", "258400", "?", "?", 0},
		"zero":      {"claude", "0", when, when, 0},
		"negative":  {"claude", "-1", when, when, 0},
		"padded":    {"claude", "03", when, when, 0},
		"wrapped":   {"claude", "9223372036854775808", when, when, 0},
	} {
		tokens := map[string]string{"ctx": "50", "ctx_at": tc.at, "ctx_window": tc.size, "ctx_window_at": tc.stamp}
		_, got := modelPanes(inTeam(pane("wN:p1", "", tc.agent, "idle", tokens), "coder-1"))
		assert.Equal(t, tc.want, got["wN:p1"].CtxWindow, name)
	}
}

// TestCurrentCtx is A61's rule, in A56's shape: a ctx counts while it is not
// older than the pane's agent process; one reported before the agent
// started is a previous agent's, and is none. With no start known, or a ctx
// with no ctx_at, it counts, as before.
func TestCurrentCtx(t *testing.T) {
	t.Parallel()
	start := modelAt.Add(-time.Minute)
	for name, tc := range map[string]struct {
		at, start time.Time
		want      string
	}{
		"reported after the agent started": {at: modelAt, start: start, want: "70"},
		"reported as the agent started":    {at: start, start: start, want: "70"},
		"reported before it started":       {at: start.Add(-time.Millisecond), start: start, want: ""},
		"no start known":                   {at: start.Add(-time.Hour), want: "70"},
		"no ctx_at":                        {start: start, want: "70"},
	} {
		p := team.Pane{Agent: "codex", Ctx: "70", CtxAt: tc.at}
		assert.Equal(t, tc.want, team.CurrentCtx(p, tc.start), name)
	}
}

// TestGateCtx: the poll's gate clears, in the model, the ctx of every boss
// and worker pane an agent before the current one left, by the starts it
// holds by pane, and leaves the rest; the snapshot then reads it as unknown.
func TestGateCtx(t *testing.T) {
	t.Parallel()
	start := modelAt.Add(-time.Minute)
	m, _ := modelPanes(
		inTeam(pane("wJ:p1", "", "codex", "working", stamped("88", start.Add(-time.Hour))), "boss"),
		inTeam(pane("wN:p1", "", "codex", "idle", stamped("70", start.Add(-time.Hour))), "coder-1"),
		inTeam(pane("wN:p2", "", "claude", "idle", stamped("40", modelAt)), "coder-1"),
		inTeam(pane("wN:p3", "", "codex", "idle", stamped("30", start.Add(-time.Hour))), "coder-1"),
	)
	team.GateCtx(&m, map[string]time.Time{"wJ:p1": start, "wN:p1": start, "wN:p2": start})

	s := team.Snapshot(m, liveProject, modelAt, nil, nil)
	require.NotNil(t, s.Boss)
	assert.Nil(t, s.Boss.Ctx, "the boss's too")
	ctxs := map[string]*int{}
	for _, a := range s.Groups[0].Agents {
		ctxs[a.PaneID] = a.Ctx
	}
	assert.Nil(t, ctxs["wN:p1"], "a previous agent's 70% is unknown")
	require.NotNil(t, ctxs["wN:p2"])
	assert.Equal(t, 40, *ctxs["wN:p2"])
	require.NotNil(t, ctxs["wN:p3"], "no start known: kept")
	assert.Equal(t, 30, *ctxs["wN:p3"])
}

// TestSidebarTokensShowTheGatedCtx: a team's pane takes its band from the
// model's ctx, as the poll gated it, so a previous agent's ctx shows
// "ctx  --"; a pane in no team keeps its own token, having no start to
// gate it by.
func TestSidebarTokensShowTheGatedCtx(t *testing.T) {
	t.Parallel()
	start := modelAt.Add(-time.Minute)
	l := teamOf([]herdr.PaneInfo{
		inTeam(pane("wN:p1", "", "codex", "idle", stamped("70", start.Add(-time.Hour))), "coder-1"),
		pane("w2:p1", "w2", "codex", "idle", stamped("70", start.Add(-time.Hour))),
	})
	l.Workspaces = append(l.Workspaces, herdr.WorkspaceInfo{WorkspaceID: "w2", Label: "notes"})
	m := team.Build(l, liveTeam, nil)
	team.GateCtx(&m, map[string]time.Time{"wN:p1": start, "w2:p1": start})

	bands := map[string]map[string]string{}
	for _, pt := range team.SidebarTokens(m, l, nil, modelAt) {
		bands[pt.PaneID] = map[string]string{"ok": pt.Tokens[team.CtxOKKey], "hot": pt.Tokens[team.CtxHotKey]}
	}
	assert.Equal(t, map[string]string{"ok": "ctx  --", "hot": ""}, bands["wN:p1"])
	assert.Equal(t, map[string]string{"ok": "", "hot": "ctx 70%"}, bands["w2:p1"])
}

// TestStartClock: the clock holds each team pane's start, the boss's too,
// while the pane shows the terminal the poll saw it on, so a reissued pane id
// gets none; each Observe replaces the last, and a nil clock knows nothing.
func TestStartClock(t *testing.T) {
	t.Parallel()
	start := modelAt.Add(-time.Minute)
	boss := inTeam(pane("wJ:p1", "", "claude", "working", nil), "boss")
	boss.TerminalID = "term_boss"
	p1 := inTeam(pane("wN:p1", "", "codex", "idle", nil), "coder-1")
	p1.TerminalID = "term_a"
	m, _ := modelPanes(boss, p1, inTeam(pane("wN:p2", "", "codex", "idle", nil), "coder-1"))

	c := &team.StartClock{}
	c.Observe(m, map[string]time.Time{"wJ:p1": start.Add(-time.Hour), "wN:p1": start, "w9:p9": start})
	assert.True(t, start.Add(-time.Hour).Equal(c.Start("wJ:p1", "term_boss")), "the boss's")
	assert.True(t, start.Equal(c.Start("wN:p1", "term_a")))
	assert.True(t, c.Start("wN:p1", "term_b").IsZero(), "another terminal: a reissued id")
	assert.True(t, c.Start("wN:p2", "").IsZero(), "no start held")
	assert.True(t, c.Start("w9:p9", "").IsZero(), "a pane in no team")

	c.Observe(m, map[string]time.Time{})
	assert.True(t, c.Start("wN:p1", "term_a").IsZero(), "replaced")
	var none *team.StartClock
	none.Observe(m, map[string]time.Time{"wN:p1": start})
	assert.True(t, none.Start("wN:p1", "term_a").IsZero())
}

// A report belongs to this agent unless its own stamp proves otherwise.
// Even after a long rest, the start second counts as this agent's.
func TestGateItemAndStage(t *testing.T) {
	t.Parallel()
	start := modelAt.Truncate(time.Second).Add(900 * time.Millisecond)
	now := start.Add(20 * time.Hour)
	old, current := report.FormatStageAt(start.Add(-time.Second)), report.FormatStageAt(start)
	for name, tc := range map[string]struct {
		itemAt, stageAt     string
		wantItem, wantStage string
	}{
		"previous agent":      {old, old, "", ""},
		"item alone renewed":  {current, old, "task", ""},
		"stage alone renewed": {old, current, "", "review"},
		"same second":         {current, current, "task", "review"},
		"missing stamps":      {"", "", "task", "review"},
		"unknown item time":   {"0" + old, old, "task", ""},
		"unknown stage time":  {old, "bad", "", "review"},
		"future stamps":       {report.FormatStageAt(now.Add(time.Hour)), report.FormatStageAt(now.Add(time.Hour)), "task", "review"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tokens := map[string]string{"item": "task", "item_at": tc.itemAt, "stage": "review", "stage_at": tc.stageAt}
			l := teamOf([]herdr.PaneInfo{
				inTeam(pane("wJ:p1", "", "codex", "idle", tokens), "boss"),
				inTeam(pane("wN:p1", "", "claude", "idle", tokens), "coder-1"),
			})
			m := team.Build(l, liveTeam, nil)
			team.GateCtx(&m, map[string]time.Time{"wJ:p1": start})
			s := team.Snapshot(m, liveProject, now, nil, nil)
			require.NotNil(t, s.Boss)
			assert.Equal(t, tc.wantItem, s.Boss.Item)
			assert.Equal(t, tc.wantStage, s.Boss.Stage)
			assert.False(t, s.Boss.StageStale)
			if tc.stageAt != current {
				assert.Nil(t, s.Boss.StageAt)
			}
			assert.Equal(t, "task", s.Groups[0].Agents[0].Item, "unknown start")
			assert.Equal(t, "review", s.Groups[0].Agents[0].Stage)
			display := map[string]map[string]string{}
			for _, pt := range team.SidebarTokens(m, l, nil, now) {
				display[pt.PaneID] = pt.Tokens
			}
			assert.Equal(t, tc.wantItem, display["wJ:p1"]["item_now"])
			assert.Equal(t, tc.wantStage, display["wJ:p1"]["stage_now"])
			assert.Empty(t, display["wJ:p1"]["stage_old"])
			assert.Equal(t, "task", display["wN:p1"]["item_now"])
		})
	}
}
