package daemon_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/daemon"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/report"
)

const rollbackPane = "w14:p1"

type rollbackSeat struct {
	report.PaneFinder
	th   *teamHerdr
	clk  *clock
	ps   *procs
	sock string
}

func newRollbackSeat(t *testing.T, known bool) *rollbackSeat {
	t.Helper()
	th := newTeamHerdr(t)
	withTeam(th)
	th.setProcs(rollbackPane, agentProc(1002, "claude"))
	ps := &procs{start: map[int]uint64{os.Getpid(): 77}}
	if known {
		ps.set(1002, 1002) // boot + 10.02 seconds
	}
	clk := &clock{now: boot.Add(15 * time.Second)}
	o := teamOpts(t, shortDir(t), th, workforceConfig(t))
	o.Now = clk.Now
	o.Hooks.StartTime = ps.startTime
	run(t, o)
	healthy(t, o.StateDir, th.fakeHerdr)
	polled(t, th.srv, 2)
	return &rollbackSeat{th: th, clk: clk, ps: ps, sock: socketPath(t, o.StateDir, th.path)}
}

func (s *rollbackSeat) ReportPaneMetadata(_ context.Context, m herdr.PaneMetadata) error {
	for k, v := range m.Tokens {
		s.th.setToken(m.PaneID, k, v)
	}
	return nil
}

func (s *rollbackSeat) write(t *testing.T, at time.Time, ctx int, item, stage string) {
	t.Helper()
	p := report.Pane{PaneID: rollbackPane, SocketPath: s.th.path, Now: func() time.Time { return at }}
	body := fmt.Sprintf(`{"context_window":{"used_percentage":%d}}`, ctx)
	_, err := report.Statusline(t.Context(), s, p, strings.NewReader(body))
	require.NoError(t, err)
	_, err = report.Stage(t.Context(), s, p, item, stage)
	require.NoError(t, err)
}

func (s *rollbackSeat) check(t *testing.T, ticks uint64, ctx *int, item, stage string) {
	t.Helper()
	polled(t, s.th.srv, 2)
	snap, err := daemon.SnapshotOf(t.Context(), s.sock, daemon.Selector{Project: "ha"})
	require.NoError(t, err)
	require.NotNil(t, snap.Boss)
	require.Equal(t, rollbackPane, snap.Boss.PaneID)
	if ticks == 0 {
		assert.Nil(t, snap.Boss.StartedAt)
	} else {
		at, err := ticksSinceBoot(ticks)
		require.NoError(t, err)
		assert.Equal(t, &at, snap.Boss.StartedAt, "the runtime keeps its original start")
	}
	assert.Equal(t, ctx, snap.Boss.Ctx, "snapshot")
	assert.Equal(t, [2]string{item, stage}, [2]string{snap.Boss.Item, snap.Boss.Stage}, "snapshot")

	pushes := panePushes(t, s.th.srv)[rollbackPane]
	require.NotEmpty(t, pushes)
	var push struct{ Tokens map[string]string }
	require.NoError(t, json.Unmarshal([]byte(pushes[len(pushes)-1]), &push))
	band := "ctx  --"
	if ctx != nil {
		band = fmt.Sprintf("ctx %d%%", *ctx)
	}
	assert.Subset(t, push.Tokens, map[string]string{"ctx_ok": band, "item_now": item, "stage_now": stage, "stage_old": ""}, "sidebar")

	boss := haStatus(t, s.sock).Boss
	require.Len(t, boss, 1)
	require.Equal(t, rollbackPane, boss[0].PaneID)
	assert.Equal(t, ctx, boss[0].Ctx, "team status")
	assert.Equal(t, [2]string{item, stage}, [2]string{boss[0].Item, boss[0].Stage}, "team status")
}

func TestReportsAfterClockRollback(t *testing.T) {
	t.Parallel()
	s := newRollbackSeat(t, true)
	s.write(t, s.clk.Now(), 31, "one", "reading")
	s.check(t, 1002, new(31), "one", "reading")
	s.clk.advance(-8 * time.Second)
	s.check(t, 1002, new(31), "one", "reading")
	s.write(t, s.clk.Now(), 40, "two", "testing")
	s.check(t, 1002, new(40), "two", "testing")
	s.clk.advance(15 * time.Second)
	s.check(t, 1002, new(40), "two", "testing")
	s.clk.advance(-17 * time.Second)
	s.write(t, s.clk.Now(), 41, "three", "review")
	s.check(t, 1002, new(41), "three", "review")
	s.clk.advance(20 * time.Second)
	s.check(t, 1002, new(41), "three", "review")
	s.write(t, s.clk.Now(), 42, "four", "done")
	s.check(t, 1002, new(42), "four", "done")
}

func TestRollbackCanExposeAnEarlierAgentsReports(t *testing.T) {
	t.Parallel()
	s := newRollbackSeat(t, true)
	s.write(t, boot.Add(time.Second), 31, "old", "left")
	s.check(t, 1002, nil, "", "")
	s.clk.advance(-4980 * time.Millisecond) // exactly the start, still reliable
	s.check(t, 1002, nil, "", "")
	s.clk.advance(-time.Millisecond)
	s.check(t, 1002, new(31), "old", "left")
	s.clk.advance(12 * time.Second)
	s.check(t, 1002, new(31), "old", "left")
}

func TestRollbackEndsWithTheProcess(t *testing.T) {
	t.Parallel()
	for _, pid := range []int{1002, 1003} {
		t.Run(fmt.Sprint(pid), func(t *testing.T) {
			t.Parallel()
			s := newRollbackSeat(t, true)
			s.clk.advance(-8 * time.Second)
			s.write(t, s.clk.Now(), 31, "old", "left")
			s.check(t, 1002, new(31), "old", "left")
			s.clk.advance(15 * time.Second)
			s.check(t, 1002, new(31), "old", "left")
			s.ps.set(pid, 2100)
			if pid != 1002 {
				s.th.setProcs(rollbackPane, agentProc(pid, "claude"))
				exit(s.ps, 1002)
			}
			s.check(t, 2100, nil, "", "")
			s.write(t, s.clk.Now(), 40, "new", "here")
			s.check(t, 2100, new(40), "new", "here")
		})
	}
}

func TestRollbackWithUnknownStart(t *testing.T) {
	t.Parallel()
	s := newRollbackSeat(t, false)
	s.clk.advance(-8 * time.Second)
	s.write(t, s.clk.Now(), 31, "one", "reading")
	s.check(t, 0, new(31), "one", "reading")
}

func TestRollbackModelAndWeeklyLimit(t *testing.T) {
	t.Parallel()
	s := newRollbackSeat(t, true)
	p := report.Pane{PaneID: rollbackPane, SocketPath: s.th.path, Now: func() time.Time { return boot.Add(time.Second) }}
	week := fmt.Sprint(boot.Add(48 * time.Hour).Unix())
	body := `{"model":{"id":"claude-opus-5-6"},"rate_limits":{"seven_day":{"used_percentage":97,"resets_at":` + week + `}}}`
	_, err := report.Statusline(t.Context(), s, p, strings.NewReader(body))
	require.NoError(t, err)
	s.clk.advance(-8 * time.Second)
	polled(t, s.th.srv, 2)
	s.clk.advance(15 * time.Second)
	polled(t, s.th.srv, 2)
	snap, err := daemon.SnapshotOf(t.Context(), s.sock, daemon.Selector{Project: "ha"})
	require.NoError(t, err)
	require.NotNil(t, snap.Boss)
	assert.Equal(t, "claude-opus-5-6", snap.Boss.Model)
	assert.Contains(t, snap.Weekly, "claude")
}
