package daemon_test

import (
	"os"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

func weeks(t *testing.T, th *teamHerdr, dir, project string) map[string]snapshot.Week {
	t.Helper()
	polled(t, th.srv, 2)
	s := servedTeam(t, socketPath(t, dir, th.path), project, func(snapshot.Snapshot) bool { return true })
	require.NotNil(t, s.Weekly)
	return s.Weekly
}

func TestWeeklyAcrossTeams(t *testing.T) {
	t.Parallel()
	th, dir := newTeamHerdr(t), shortDir(t)
	withTeam(th)
	cfg := liveConfig(t, "[projects.ha]\nrepo = \"/y\"\nshort = \"ha\"\nlayout = \"tabs\"\n")
	o := teamOpts(t, dir, th, cfg)
	o.Now = (&clock{now: time.Unix(4000000001, 0)}).Now
	for _, id := range []string{"wJ:p1", "w2:p1", "wN:p4", "wY:p1"} {
		reportLimits(th, id, "- 91@4000010000")
	}
	th.setToken("wJ:p1", "model_at", "3999999999999")
	reportLimits(th, "w14:p2", "- 12@4000009000")
	th.setToken("wY:p1", "codex_week", "59@4000010000@4000000000123")
	th.setPane("w14:p1", "agent", "codex")
	th.setToken("w14:p1", "codex_week", "85@4000010000@4000000000122")
	th.setToken("wN:p1", "codex_week", "90@4000010000@4000000000124")
	ctxRun(t, o, &lockedLog{})
	for _, project := range []string{liveProject, "ha"} {
		got := weeks(t, th, dir, project)
		require.Equal(t, 12, got["claude"].Used)
		require.Equal(t, 59, got["codex"].Used)
		require.Equal(t, int64(4000000000123), got["codex"].ReportedAt.UnixMilli())
		panes := th.listedPanes()
		slices.Reverse(panes)
		th.setPanes(panes)
	}
	th.setToken("w14:p1", "codex_week", "8@4000010001@4000000000123")
	require.Equal(t, 8, weeks(t, th, dir, "ha")["codex"].Used)
	th.setToken("wY:p1", "codex_week", "9@4000010001@4000000000123")
	require.Equal(t, 9, weeks(t, th, dir, liveProject)["codex"].Used)
}

func TestWeeklyIdleRestartAndReplay(t *testing.T) {
	t.Parallel()
	th, dir := newTeamHerdr(t), shortDir(t)
	now := &clock{now: time.Unix(4000000000, 0)}
	o := teamOpts(t, dir, th, liveConfig(t, ""))
	o.Now = now.Now
	th.setProcs("wY:p1", agentProc(1002, "codex"))
	o.Hooks.StartTime = (&procs{start: map[int]uint64{os.Getpid(): 77, 1002: 1002}}).startTime
	o.Hooks.StartedAt = func(uint64) (time.Time, error) { return time.Unix(3999999999, 0), nil }
	r, _ := ctxRun(t, o, &lockedLog{})
	read := func() int { return len(weeks(t, th, dir, liveProject)) }
	for _, token := range []string{"1@4000010800@3999999998999", "0@4000010800@4000000000001", "101@4000010800@4000000000000", "1@4000010800@bad"} {
		th.setToken("wY:p1", "codex_week", token)
		require.Zero(t, read(), token)
	}
	reportLimits(th, "wN:p1", "- 12@4000010800")
	th.setToken("wY:p1", "codex_week", "59@4000010800@4000000000000")
	require.Equal(t, 2, read())
	th.setToken("wN:p1", "usage", "")
	th.setToken("wY:p1", "codex_week", "")
	now.advance(2 * time.Hour)
	require.Equal(t, 2, read())
	panes := th.listedPanes()
	th.setPanes(panes[:0])
	require.Equal(t, 2, read())
	th.setPanes(panes)
	th.setToken("wY:p1", "codex_week", "99@4000010900@3999999999999")
	now.advance(time.Hour)
	require.Zero(t, read())
	stop(t, r)
	ctxRun(t, restarted(o), &lockedLog{})
	require.Equal(t, 99, weeks(t, th, dir, liveProject)["codex"].Used)
}

func TestWeeklyCannotClaimWarning(t *testing.T) {
	t.Parallel()
	th, dir := newTeamHerdr(t), shortDir(t)
	th.setAgents(named("wJ:p1", "ag-boss"))
	th.setPane("wJ:p1", "agent", "codex")
	th.setToken("wJ:p1", "codex_week", "99@4000005000@4000000000000")
	reportLimits(th, "wN:p1", "- 99@4000005000")
	o := teamOpts(t, dir, th, liveConfig(t, ""))
	o.Now = (&clock{now: time.Unix(4000000000, 0)}).Now
	r, _ := ctxRun(t, o, &lockedLog{})
	require.Len(t, weeks(t, th, dir, liveProject), 2)
	require.Empty(t, toasts(t, th))
	reportLimits(th, "wJ:p1", "- 95@4000005000")
	th.setPane("wJ:p1", "agent", "claude")
	require.Equal(t, 99, weeks(t, th, dir, liveProject)["claude"].Used)
	got := toasts(t, th)
	require.Len(t, got, 1)
	require.Contains(t, got[0].Title, "95% of the 7d")
	stop(t, r)
	th.setPanes([]map[string]any{})
	ctxRun(t, restarted(o), &lockedLog{})
	require.Empty(t, weeks(t, th, dir, liveProject))
}

// Status must date the poll's reports again even if no later poll has run.
func TestStatusReadsWeeklyLimits(t *testing.T) {
	t.Parallel()
	th, dir := newTeamHerdr(t), shortDir(t)
	withTeam(th)
	o := teamOpts(t, dir, th, workforceConfig(t))
	now := &clock{now: time.Unix(4000000179, 0)}
	o.Now = now.Now
	reportLimits(th, "w14:p2", "- 94@4000010000")
	th.setPane("w14:p1", "agent", "codex")
	th.setToken("w14:p1", "codex_week", "95@4000010000@4000000001000")
	ctxRun(t, o, &lockedLog{})
	require.Len(t, weeks(t, th, dir, "ha"), 2)
	sock := socketPath(t, dir, th.path)
	line := haStatus(t, sock).ProviderAdvice
	require.Contains(t, line, "Workers — Claude 1, Codex 0, unknown 0")
	require.Contains(t, line, "Claude 6% (179s ago), Codex 5% (178s ago)")
	require.Contains(t, line, "Suggest Claude next because Codex has 5% or less left")
	now.advance(time.Second)
	line = haStatus(t, sock).ProviderAdvice
	require.Contains(t, line, "Claude 6% (stale, 180s ago), Codex 5% (179s ago)")
	require.Contains(t, line, "Suggest Claude next because Codex has 5% or less left")
	now.advance(time.Second)
	line = haStatus(t, sock).ProviderAdvice
	require.Contains(t, line, "Codex 5% (stale, 180s ago)")
	require.Contains(t, line, "Suggest Claude next because Codex has 5% or less left")
}

func TestStatusKeepsWeeklyLimitsAfterWorkspaceRename(t *testing.T) {
	t.Parallel()
	th, dir := newTeamHerdr(t), shortDir(t)
	withTeam(th)
	seedRow(t, dir, th, "ha-coder-1", "w14:p2", "term_w14:p2", 0, 0)
	o := teamOpts(t, dir, th, workforceConfig(t))
	o.Now = (&clock{now: time.Unix(4000000001, 0)}).Now
	reportLimits(th, "w14:p1", "- 100@4000010000")
	th.setPane("w14:p2", "agent", "codex")
	th.setToken("w14:p2", "codex_week", "10@4000010000@4000000000000")
	ctxRun(t, o, &lockedLog{})
	require.Len(t, weeks(t, th, dir, "ha"), 2)

	th.relabel("w14", "away")
	polled(t, th.srv, 2)
	got := haStatus(t, socketPath(t, dir, th.path))
	require.Empty(t, got.Workspaces)
	require.Contains(t, got.ProviderAdvice, "Workers — Claude 0, Codex 1, unknown 0")
	require.Contains(t, got.ProviderAdvice, "Claude 0% (1s ago), Codex 90% (1s ago)")
	require.Contains(t, got.ProviderAdvice, "Suggest Codex next because Claude has 5% or less left")
}
