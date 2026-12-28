package workforce_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// TestStatus: every configured group with its counts, and any type found in
// herdr; members named by row, else tab label; ctx null unless a percentage
// on a pane herdr detects an agent in (ADR-001 A27); idle_s from the poll's
// clock; the boss's panes apart, named by pane id.
func TestStatus(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	coder := f.h.addTab(f.ws, "ha-coder-1", "claude", "idle")
	f.bindRow(t, "ha-coder-1", "coder", coder)
	hand := f.h.addTab(f.ws, "ha-designer-1", "claude", "working")
	split := f.h.addPane(f.boss, "", "unknown")
	f.h.setPane(coder, func(p *fakePane) {
		p.tokens = map[string]string{"ctx": "42", "item": "NERD-5254", "stage": "build_test"}
	})
	f.h.setPane(hand, func(p *fakePane) { p.tokens = map[string]string{"ctx": "42%"} })
	f.h.setPane(split, func(p *fakePane) { p.name, p.tokens = "ha-hooked", map[string]string{"ctx": "61"} })
	t0 := time.Date(2026, 10, 19, 21, 0, 0, 0, time.UTC)
	f.svc.Now = func() time.Time { return t0.Add(90 * time.Second) }
	f.svc.Idle.Observe(team.Model{Projects: []team.Project{{Name: "herdr-agentisan", Groups: []team.Group{{Name: "coder", Workers: []team.Worker{{Pane: team.Pane{ID: coder, Status: team.StatusIdle}}}}}}}}, t0)

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	ctx42, idle90 := 42, int64(90)
	assert.Equal(t, "herdr-agentisan", got.Project)
	assert.Equal(t, "tabs", got.Layout)
	assert.Equal(t, []string{f.ws}, got.Workspaces)
	require.Len(t, got.Groups, 4)
	assert.Equal(t, workforce.GroupStatus{
		Name: "coder", Purpose: "Implement, refactor and test changes", DefaultProvider: "claude", Workers: 2, Slots: 3, Occupied: 1, Open: 2, Configured: true, Targets: []string{f.ws},
		Members: []workforce.Member{{ID: "ha-coder-1", Recorded: true, Generation: new(int64), PaneID: coder, Agent: "claude", Status: "idle", Ctx: &ctx42, Item: "NERD-5254", Stage: "build_test", IdleS: &idle90}},
	}, got.Groups[0])
	assert.Equal(t, workforce.GroupStatus{Name: "qa", Purpose: "Test the finished change independently", DefaultProvider: "claude", Workers: 1, Slots: 1, Open: 1, Configured: true, Targets: []string{}, Members: []workforce.Member{}}, got.Groups[1])
	assert.Equal(t, "review", got.Groups[2].Name)
	assert.Equal(t, "codex", got.Groups[2].DefaultProvider)
	assert.Equal(t, workforce.GroupStatus{
		Name: "designer", Occupied: 1, Targets: []string{f.ws},
		Members: []workforce.Member{{ID: "ha-designer-1", PaneID: hand, Agent: "claude", Status: "working"}},
	}, got.Groups[3], "a type found but not configured has no slots, and a ctx that is not a percentage is null")
	assert.Equal(t, []workforce.Member{
		{ID: f.boss, PaneID: f.boss, Agent: "claude", Status: "working"},
		{ID: split, PaneID: split, Status: "unknown"},
	}, got.Boss, "named by pane id: the boss's tab holds more than the boss; a ctx a Codex left in a named shell is null")

	f.svc.Now = func() time.Time { return t0.Add(-5 * time.Second) }
	got, err = f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.Equal(t, int64(0), *got.Groups[0].Members[0].IdleS, "a clock stepped back reports no rest, not a negative one")
}

func statusFields(t *testing.T, v any) map[string]json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &fields))
	return fields
}

func TestStatusReportsGenerationZeroAndReuse(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.worker(t, "ha-coder-1", "coder")
	check := func(want string) {
		t.Helper()
		got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
		require.NoError(t, err)
		require.Len(t, got.Groups[0].Members, 1)
		m := got.Groups[0].Members[0]
		assert.Equal(t, w.ID, m.ID)
		assert.Equal(t, want, string(statusFields(t, m)["generation"]))
	}
	check("0")

	f.exec(t, "UPDATE workers SET generation = 1 WHERE logical_id = ?", w.ID) // an id reused before A80 held it for good
	check("1")
}

func TestStatusNeverBorrowsALostGenerationByLabel(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	const id = "ha-coder-1"
	f.bindRow(t, id, "coder", "w10:p99")
	f.markLost(t, id)
	pane := f.h.addTab(f.ws, id, "claude", "idle")

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	require.Len(t, got.Groups[0].Members, 1)
	m := got.Groups[0].Members[0]
	assert.Equal(t, workforce.Member{ID: pane, PaneID: pane, Agent: "claude", Status: "idle"}, m, "retiring the id would end the lost row, not this pane")
	assert.NotContains(t, statusFields(t, m), "generation")
	assert.NotContains(t, statusFields(t, got.Boss[0]), "generation")
	require.Len(t, got.Unbound, 1)
	assert.Equal(t, id, got.Unbound[0].ID)
	assert.Equal(t, "0", string(statusFields(t, got.Unbound[0])["generation"]))
}

// TestStatusListsARecordedWorkerWhereverItsTabIs (#254): a worker whose tab
// was renamed, or moved to another workspace, is a member of its row's group
// and takes its slot, and the group its tab now names has neither.
func TestStatusListsARecordedWorkerWhereverItsTabIs(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	renamed := f.h.addTab(f.ws, "ha-qa-9", "claude", "idle")
	f.bindRow(t, "ha-coder-1", "coder", renamed)
	away := f.h.addWorkspace("elsewhere")
	moved := f.h.addTab(away, "notes", "claude", "idle")
	f.bindRow(t, "ha-coder-2", "coder", moved)

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.Equal(t, workforce.GroupStatus{
		Name: "coder", Purpose: "Implement, refactor and test changes", DefaultProvider: "claude", Workers: 2, Slots: 3, Occupied: 2, Open: 1, Configured: true, Targets: []string{f.ws, away},
		Members: []workforce.Member{
			{ID: "ha-coder-1", Recorded: true, Generation: new(int64), PaneID: renamed, Agent: "claude", Status: "idle"},
			{ID: "ha-coder-2", Recorded: true, Generation: new(int64), PaneID: moved, Agent: "claude", Status: "idle"},
		},
	}, got.Groups[0])
	assert.Equal(t, 0, got.Groups[1].Occupied)
	assert.Empty(t, got.Groups[1].Members)
	assert.Empty(t, got.Unbound)

	_, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: got.Groups[0].Open + 1})
	require.ErrorIs(t, err, workforce.ErrSlotCap)
}

// TestStatusLeavesOutAnotherTeamsWorker (#254): a pane another team's live
// row binds, in this team's worker tab, takes none of this team's slots; a
// hand-started agent beside it takes one.
func TestStatusLeavesOutAnotherTeamsWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	theirs := f.h.addTab(f.ws, "ha-coder-5", "claude", "idle")
	f.bindRow(t, "zz-coder-1", "coder", theirs)
	f.moveProject(t, "zz-coder-1", "other")
	hand := f.h.addPane(theirs, "claude", "idle")

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.Equal(t, 1, got.Groups[0].Occupied)
	assert.Equal(t, []workforce.Member{{ID: hand, PaneID: hand, Agent: "claude", Status: "idle"}}, got.Groups[0].Members)
}

// TestStatusNamesAPaneAsRetireTakesIt (#254): an unrecorded pane bears its
// tab's label only when retire takes that pane by it. Beside a recorded
// worker, second in its tab, or under an ended worker's id, it is named by
// its pane id. Retiring each by its id closes the pane listed under it.
func TestStatusNamesAPaneAsRetireTakesIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	beside := f.h.addPane(f.worker(t, "ha-coder-1", "coder").PaneID, "claude", "idle")
	first := f.h.addTab(f.ws, "ha-coder-2", "claude", "idle")
	second := f.h.addPane(first, "claude", "idle")
	ended := f.h.addTab(f.ws, "ha-coder-3", "claude", "idle")
	f.bindRow(t, "ha-coder-3", "coder", "w10:p99")
	require.NoError(t, f.st.SetWorkerStatus(t.Context(), store.Worker{LogicalID: "ha-coder-3"}, store.StatusRetired, time.Now()))
	hand := f.h.addTab(f.ws, "ha-coder-4", "claude", "idle")
	f.bindRow(t, "ha-qa-1", "qa", f.h.addPane(hand, "claude", "idle"))

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	ids := map[string]string{}
	for _, m := range got.Groups[0].Members {
		if !m.Recorded {
			ids[m.PaneID] = m.ID
		}
	}
	assert.Equal(t, map[string]string{beside: beside, first: "ha-coder-2", second: second, ended: ended, hand: hand}, ids)
	for pane, id := range ids {
		res, err := f.svc.Retire(t.Context(), workforce.RetireRequest{Target: id})
		require.NoError(t, err, id)
		assert.Equal(t, pane, res.PaneID, id)
		assert.Equal(t, workforce.OutcomeRetired, res.Outcome, id)
	}
}

// TestStatusShowsACodexWorker (NERD-5507): a Codex worker's member shows its
// agent, status and ctx as a Claude's does, and a Codex started by hand in
// a group's tab takes the group's slot. A reviewer the fixture adds by its
// group alone is a Codex, as review's default provider says.
func TestStatusShowsACodexWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.workerAs(t, "ha-coder-1", "coder", "codex")
	f.h.setPane(w.PaneID, func(p *fakePane) { p.status, p.tokens = "working", map[string]string{"ctx": "55"} })
	hand := f.h.addTab(f.ws, "ha-qa-2", "codex", "done")
	reviewer := f.worker(t, "ha-review-1", "review")

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	ctx55 := 55
	require.Len(t, got.Groups, 3)
	assert.Equal(t, workforce.GroupStatus{
		Name: "coder", Purpose: "Implement, refactor and test changes", DefaultProvider: "claude", Workers: 2, Slots: 3, Occupied: 1, Open: 2, Configured: true, Targets: []string{f.ws},
		Members: []workforce.Member{{ID: "ha-coder-1", Recorded: true, Generation: new(int64), PaneID: w.PaneID, Agent: "codex", Status: "working", Ctx: &ctx55}},
	}, got.Groups[0])
	assert.Equal(t, workforce.GroupStatus{
		Name: "qa", Purpose: "Test the finished change independently", DefaultProvider: "claude", Workers: 1, Slots: 1, Occupied: 1, Configured: true, Targets: []string{f.ws},
		Members: []workforce.Member{{ID: "ha-qa-2", PaneID: hand, Agent: "codex", Status: "done"}},
	}, got.Groups[1], "a Codex started by hand takes the slot")
	assert.Equal(t, []workforce.Member{{ID: "ha-review-1", Recorded: true, Generation: new(int64), PaneID: reviewer.PaneID, Agent: "codex", Status: "idle"}}, got.Groups[2].Members, "review's workers are Codex")
}

// TestStatusLeavesOutTheDashboard is the cutover's F2: the team's dashboard
// pane in the boss's tab, labelled as team up labels it or with the title
// prefix+d gives it, is no boss member; a plain shell split there still is.
func TestStatusLeavesOutTheDashboard(t *testing.T) {
	t.Parallel()
	f := upFixture(t, teamConfig)
	byTeamUp := f.h.addPane(f.boss, "", "unknown")
	f.h.setPane(byTeamUp, func(p *fakePane) { p.label = "ha-dashboard" })
	byKey := f.h.addPane(f.boss, "", "unknown")
	f.h.setPane(byKey, func(p *fakePane) { p.label = dashTitle })
	split := f.h.addPane(f.boss, "", "unknown")

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.Equal(t, []workforce.Member{
		{ID: f.boss, PaneID: f.boss, Agent: "claude", Status: "working"},
		{ID: split, PaneID: split, Status: "unknown"},
	}, got.Boss)
}

// TestStatusStage: each member's stage carries its stage_at, in UTC, and
// stage_stale from the poll's clock, the same rule the snapshot uses (ADR-001
// A42): the coder worked a turn the clock saw whole and reported nothing in
// it; the designer reported during its turn; the boss's named shell, whose
// agent herdr no longer detects, is stale whatever the clock saw, and a
// stage_at that is no time is null.
func TestStatusStage(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	coder := f.h.addTab(f.ws, "ha-coder-1", "claude", "idle")
	f.bindRow(t, "ha-coder-1", "coder", coder)
	hand := f.h.addTab(f.ws, "ha-designer-1", "claude", "idle")
	split := f.h.addPane(f.boss, "", "unknown")
	t0 := time.Date(2026, 10, 19, 21, 0, 0, 0, time.UTC)
	reported := t0.Add(-time.Hour)
	f.h.setPane(coder, func(p *fakePane) {
		p.tokens = map[string]string{"item": "NERD-5254", "stage": "build_test", "stage_at": strconv.FormatInt(reported.Unix(), 10)}
	})
	f.h.setPane(hand, func(p *fakePane) {
		p.tokens = map[string]string{"stage": "review", "stage_at": strconv.FormatInt(t0.Add(4*time.Second).Unix(), 10)}
	})
	f.h.setPane(split, func(p *fakePane) {
		p.name, p.tokens = "ha-hooked", map[string]string{"stage": "waiting: boss", "stage_at": "soon"}
	})
	model := func(st team.Status) team.Model {
		pane := func(id string) team.Worker {
			return team.Worker{Pane: team.Pane{ID: id, Agent: "claude", Status: st, Stage: "build_test"}}
		}
		return team.Model{Projects: []team.Project{{Name: "herdr-agentisan", Groups: []team.Group{{Name: "coder", Workers: []team.Worker{pane(coder)}}}}}}
	}
	for i, st := range []team.Status{team.StatusIdle, team.StatusWorking, team.StatusIdle, team.StatusIdle} {
		f.svc.Idle.Observe(model(st), t0.Add(time.Duration(3*i)*time.Second))
	}
	f.svc.Now = func() time.Time { return t0.Add(90 * time.Second) }

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	members := map[string]workforce.Member{}
	for _, g := range got.Groups {
		for _, m := range g.Members {
			members[m.PaneID] = m
		}
	}
	for _, m := range got.Boss {
		members[m.PaneID] = m
	}
	require.Contains(t, members, coder)
	assert.True(t, members[coder].StageStale, "a turn that reported nothing has ended")
	require.NotNil(t, members[coder].StageAt)
	assert.Equal(t, reported, *members[coder].StageAt)
	assert.Equal(t, time.UTC, members[coder].StageAt.Location())
	assert.False(t, members[hand].StageStale, "the clock saw no turn of it")
	require.NotNil(t, members[hand].StageAt)
	assert.True(t, members[split].StageStale, "no agent detected")
	assert.Nil(t, members[split].StageAt)

	raw, err := json.Marshal(members[coder])
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"stage_stale":true,"stage_at":"2026-10-19T20:00:00Z"`)
	raw, err = json.Marshal(members[split])
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"stage_stale":true,"stage_at":null`)
}

// TestStatusCountsEveryTakenSlot: an agent started by hand takes a slot, and
// so does a pane a live row binds whose agent is not up yet; a row whose
// terminal herdr no longer lists takes none, and nor does a lost one, whose
// pane id is only where it was last seen (A35). Both are listed unbound, and
// another team's rows are not.
func TestStatusCountsEveryTakenSlot(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.addTab(f.ws, "ha-coder-7", "claude", "working")
	starting := f.h.addTab(f.ws, "ha-coder-1", "", "unknown")
	f.bindRow(t, "ha-coder-1", "coder", starting)
	f.h.addTab(f.ws, "ha-coder-2", "", "unknown")  // a shell, bound by nothing
	f.bindRow(t, "ha-coder-3", "coder", "w10:p99") // its pane is gone
	f.exec(t, "UPDATE workers SET generation = 7 WHERE logical_id = ?", "ha-coder-3")
	reissued := f.h.addTab(f.ws, "ha-coder-4", "claude", "idle")
	f.bindRow(t, "ha-coder-4", "coder", reissued)
	f.markLost(t, "ha-coder-4")
	f.bindRow(t, "zz-coder-1", "coder", "w10:p98")
	f.moveProject(t, "zz-coder-1", "other")

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.Contains(t, got.ProviderAdvice, "Workers — Claude 2, Codex 0, unknown 1")
	assert.Equal(t, 3, got.Groups[0].Occupied, "the lost row's pane still runs an agent")
	assert.Equal(t, 0, got.Groups[0].Open)
	require.Len(t, got.Groups[0].Members, 4)
	assert.False(t, got.Groups[0].Members[3].Recorded, "a lost row binds nothing: %+v", got.Groups[0].Members[3])
	assert.Equal(t, []workforce.UnboundWorker{
		{ID: "ha-coder-3", Group: "coder", PaneID: "w10:p99", Status: "active", Generation: 7},
		{ID: "ha-coder-4", Group: "coder", PaneID: reissued, Status: "lost", Generation: 0},
	}, got.Unbound)
}

// TestStatusOrdersTheGroupsItFinds: the team model's types first, then every
// other type, configured or found in herdr, by name; a team herdr shows no
// workspace of has no model order, and is by name.
func TestStatusOrdersTheGroupsItFinds(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig+"\n[projects.herdr-agentisan.groups.zeta]\nworkers = 0\nslots = 1\n")
	for _, label := range []string{"ha-mu-1", "ha-alpha-1", "ha-beta-1"} {
		f.h.addTab(f.ws, label, "claude", "idle")
	}

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	var names []string
	for _, g := range got.Groups {
		names = append(names, g.Name)
	}
	assert.Equal(t, []string{"coder", "qa", "review", "alpha", "beta", "mu", "zeta"}, names)

	g := newFixture(t, teamConfig+"\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n[projects.assay.groups.research]\nworkers = 0\nslots = 1\n[projects.assay.groups.librarian]\nworkers = 0\nslots = 1\n")
	got, err = g.svc.Status(t.Context(), workforce.StatusRequest{Selector: workforce.Selector{Project: "assay"}})
	require.NoError(t, err)
	names = nil
	for _, gs := range got.Groups {
		names = append(names, gs.Name)
	}
	assert.Equal(t, []string{"librarian", "research"}, names, "not the types' order, research before librarian")
}

// TestStatusOfATeamWithNoWorkspace: a configured tabs team herdr shows no
// workspace for lists its configured groups by name, each with every slot
// open and nothing found, and answers empty lists, never null: workspaces,
// each group's targets and members, the boss and the unbound rows (QA #39
// item 4).
func TestStatusOfATeamWithNoWorkspace(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig+"\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n[projects.assay.groups.research]\nworkers = 0\nslots = 1\n[projects.assay.groups.qa]\nworkers = 1\nslots = 2\n")

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{Selector: workforce.Selector{Project: "assay"}})
	require.NoError(t, err)
	const advice = "Workers — Claude 0, Codex 0, unknown 0. Weekly left — Claude unknown, Codex unknown. " +
		"Review runs on Codex only. The debugger runs on Claude only. " +
		"For other roles, choose with worker spawn --provider. Use counts only until both limits are current. " +
		"Counts are even. Use the target group's default_provider."
	assert.Equal(t, workforce.StatusResult{
		ProviderAdvice: advice,
		Project:        "assay", Layout: "tabs", Workspaces: []string{},
		Groups: []workforce.GroupStatus{
			{Name: "qa", Purpose: "Test the finished change independently", DefaultProvider: "claude", Workers: 1, Slots: 2, Occupied: 0, Open: 2, Configured: true, Targets: []string{}, Members: []workforce.Member{}},
			{Name: "research", Purpose: "Investigate a question before a change", DefaultProvider: "claude", Workers: 0, Slots: 1, Occupied: 0, Open: 1, Configured: true, Targets: []string{}, Members: []workforce.Member{}},
		},
		Boss: []workforce.Member{}, Unbound: []workforce.UnboundWorker{},
	}, got, "empty lists, not nil ones")
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.JSONEq(t, `{"project":"assay","layout":"tabs","provider_advice":"`+advice+`","workspaces":[],"groups":[`+
		`{"name":"qa","purpose":"Test the finished change independently","default_provider":"claude","workers":1,"slots":2,"occupied":0,"open":2,"configured":true,"targets":[],"members":[]},`+
		`{"name":"research","purpose":"Investigate a question before a change","default_provider":"claude","workers":0,"slots":1,"occupied":0,"open":1,"configured":true,"targets":[],"members":[]}],`+
		`"boss":[],"unbound":[]}`, string(raw))
}

// TestStatusOfADescriptionOnlyGroup: a group that only describes is no
// worker type (ADR-001 A36), so it is listed only as herdr shows it, never
// as configured; a group that sets both counts to 0 is still one.
func TestStatusOfADescriptionOnlyGroup(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig+`
description = "Check release candidates"

[projects.herdr-agentisan.groups.clerk]
description = "keeps Linear in sync"

[projects.herdr-agentisan.groups.zeta]
workers = 0
slots = 0
description = "parked"
`)
	byName := func() map[string]workforce.GroupStatus {
		t.Helper()
		got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
		require.NoError(t, err)
		out := map[string]workforce.GroupStatus{}
		for _, g := range got.Groups {
			out[g.Name] = g
		}
		return out
	}

	groups := byName()
	assert.Equal(t, "Check release candidates", groups["review"].Purpose)
	assert.NotContains(t, groups, "clerk", "a group that only describes, which herdr does not show, is not listed")
	assert.Equal(t, workforce.GroupStatus{Name: "zeta", Purpose: "parked", DefaultProvider: "claude", Configured: true, Targets: []string{}, Members: []workforce.Member{}}, groups["zeta"], "a group with both counts set to 0 is a configured type")

	clerk := f.h.addTab(f.ws, "ha-clerk-1", "claude", "idle")
	assert.Equal(t, workforce.GroupStatus{
		Name: "clerk", Purpose: "keeps Linear in sync", Occupied: 1, Targets: []string{f.ws},
		Members: []workforce.Member{{ID: "ha-clerk-1", PaneID: clerk, Agent: "claude", Status: "idle"}},
	}, byName()["clerk"], "one herdr shows is listed as found, not configured")

	only := newFixture(t, "schema_version = 1\n[projects.herdr-agentisan]\nrepo = \"REPO\"\nshort = \"ha\"\nlayout = \"tabs\"\n[projects.herdr-agentisan.groups.clerk]\ndescription = \"keeps Linear in sync\"\n")
	got, err := only.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.Empty(t, got.Groups, "a team whose every group only describes has no worker type")
	assert.NotNil(t, got.Groups, "an empty list, not null")
}

// TestStatusPicksTheTeam: --project wins; else the team whose workspace holds
// the caller's pane, as FindCallerPane confirmed it; else the only tabs team;
// else it is refused. No caller pane, as when FindCallerPane confirms none,
// takes the fallbacks.
func TestStatusPicksTheTeam(t *testing.T) {
	t.Parallel()
	two := teamConfig + "\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n[projects.assay.groups.coder]\nworkers = 0\nslots = 2\n"
	f := newFixture(t, two)
	as := f.h.addWorkspace("assay")
	asBoss := f.h.addTab(as, "as-boss", "claude", "idle")

	for name, tc := range map[string]struct {
		sel  workforce.Selector
		want string
	}{
		"the caller's team":                 {sel: workforce.Selector{CallerPane: asBoss}, want: "assay"},
		"--project beats the caller's pane": {sel: workforce.Selector{Project: "herdr-agentisan", CallerPane: asBoss}, want: "herdr-agentisan"},
	} {
		got, err := f.svc.Status(t.Context(), workforce.StatusRequest{Selector: tc.sel})
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got.Project, name)
	}

	_, err := f.svc.Status(t.Context(), workforce.StatusRequest{Selector: workforce.Selector{CallerPane: "w99:p9"}})
	require.ErrorIs(t, err, workforce.ErrBadRequest, "two tabs teams and the caller in neither")
	_, err = f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.ErrorIs(t, err, workforce.ErrBadRequest, "two tabs teams and no caller pane")
	assert.Contains(t, err.Error(), "assay, herdr-agentisan")
	_, err = f.svc.Status(t.Context(), workforce.StatusRequest{Selector: workforce.Selector{Project: "nope"}})
	require.ErrorIs(t, err, workforce.ErrUnknownProject)
	assert.Contains(t, err.Error(), "configured: assay, herdr-agentisan")

	g := newFixture(t, teamConfig)
	got, err := g.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.Equal(t, "herdr-agentisan", got.Project, "no caller pane falls back to the only tabs team")

	broken := newFixture(t, "schema_version = 1\n[projects.herdr-agentisan]\nrepo = \"REPO\"\nlayout = \"grid\"\n")
	_, err = broken.svc.Status(t.Context(), workforce.StatusRequest{})
	require.ErrorIs(t, err, workforce.ErrConfig)
}

func TestACallerInAFormerSpaceIsInNoTeam(t *testing.T) {
	t.Parallel()
	for _, extra := range []string{"", "\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n"} {
		f := newFixture(t, teamConfig+extra)
		pane := f.h.addTab(f.h.addWorkspace("◆ coders"), "1", "", "")
		got, err := f.svc.Status(t.Context(), workforce.StatusRequest{Selector: workforce.Selector{CallerPane: pane}})
		if extra == "" {
			assert.NoError(t, err)
			assert.Equal(t, "herdr-agentisan", got.Project)
		} else {
			assert.ErrorIs(t, err, workforce.ErrBadRequest)
			assert.ErrorContains(t, err, "--project")
		}
	}
}

// TestStatusRefusesAUserOnlyKeyFromTheRepoFile: team status reads the
// project's committed repo file, so one that sets a key only the user's own
// layers may set is refused (ADR-001 A46): ErrConfig with settings' own
// ErrInvalid, naming the key, its layer and file, and never the value.
func TestStatusRefusesAUserOnlyKeyFromTheRepoFile(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.repoFile(t, "[spawn]\nshell_ready_keys = [\"from-the-repo\"]\n")

	_, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.ErrorIs(t, err, workforce.ErrConfig)
	require.ErrorIs(t, err, settings.ErrInvalid)
	assert.Contains(t, err.Error(), "spawn.shell_ready_keys (repo, ")
	assert.Contains(t, err.Error(), settings.RepoFileName)
	assert.NotContains(t, err.Error(), "from-the-repo", "never the value")
}

// paneFinder is a herdr whose panes answer pane.process_info by any id in
// panes, aliases included, and pane.list with listed; or fail with failing.
type paneFinder struct {
	panes   map[string]herdr.ProcessInfo
	listed  []herdr.PaneInfo
	failing error
}

func (f paneFinder) PaneProcessInfo(_ context.Context, id string) (herdr.ProcessInfo, error) {
	if info, ok := f.panes[id]; ok || f.failing != nil {
		return info, f.failing
	}
	return herdr.ProcessInfo{}, herdr.ErrPaneNotFound
}

func (f paneFinder) ListPanes(context.Context) ([]herdr.PaneInfo, error) { return f.listed, nil }

// TestFindCallerPane: HERDR_PANE_ID counts only when one of its pane's
// processes is in the command's lineage, so an alias resolves, and an id
// reissued to another team's pane yields the caller's own pane, else none,
// and selection takes its fallbacks (TestStatusPicksTheTeam).
func TestFindCallerPane(t *testing.T) {
	t.Parallel()
	// The command (5000) runs in w1:p1's shell (600); w2:p1, in another
	// team's workspace, runs 7000.
	procs := map[int]report.Stat{5000: {PPID: 600, Start: 90}, 600: {PPID: 1, Start: 40}}
	lineage := report.ReadLineage(5000, func(pid int) (report.Stat, error) {
		s, ok := procs[pid]
		if !ok {
			return report.Stat{}, errors.New("no such process")
		}
		return s, nil
	})
	ours, theirs := herdr.ProcessInfo{PaneID: "w1:p1", ShellPID: 600}, herdr.ProcessInfo{PaneID: "w2:p1", ShellPID: 7000}
	both := paneFinder{panes: map[string]herdr.ProcessInfo{"w1:p1": ours, "w9:p9": ours, "w2:p1": theirs}, listed: []herdr.PaneInfo{{PaneID: "w1:p1"}, {PaneID: "w2:p1"}}}
	failing := paneFinder{failing: herdr.ErrAPI}
	for name, tc := range map[string]struct {
		frozen  string
		h       paneFinder
		lineage *report.Lineage
		want    string
		err     error
	}{
		"the caller's pane":                      {frozen: "w1:p1", h: both, lineage: lineage, want: "w1:p1"},
		"a frozen alias, as herdr resolves it":   {frozen: "w9:p9", h: both, lineage: lineage, want: "w1:p1"},
		"an id reissued to another team's pane":  {frozen: "w2:p1", h: both, lineage: lineage, want: "w1:p1"},
		"that, and the caller's pane gone: none": {frozen: "w2:p1", h: paneFinder{panes: map[string]herdr.ProcessInfo{"w2:p1": theirs}, listed: []herdr.PaneInfo{{PaneID: "w2:p1"}}}, lineage: lineage},
		"two panes run the lineage: none": {frozen: "w8:p8", h: paneFinder{
			panes:  map[string]herdr.ProcessInfo{"w1:p1": ours, "w3:p1": {PaneID: "w3:p1", ShellPID: 600}},
			listed: []herdr.PaneInfo{{PaneID: "w1:p1"}, {PaneID: "w3:p1"}},
		}, lineage: lineage},
		"no lineage confirms nothing, herdr unasked": {frozen: "w1:p1", h: failing},
		"no HERDR_PANE_ID, herdr unasked":            {h: failing, lineage: lineage},
		"a failing herdr is ErrHerdr":                {frozen: "w1:p1", h: failing, lineage: lineage, err: workforce.ErrHerdr},
	} {
		got, err := workforce.FindCallerPane(t.Context(), tc.h, report.Pane{SocketPath: "unused", PaneID: tc.frozen, Lineage: tc.lineage})
		if tc.err != nil {
			require.ErrorIs(t, err, tc.err, name)
			continue
		}
		require.NoError(t, err, name)
		assert.Equal(t, tc.want, got, name)
	}
}

// TestSelectorFor: --project is the team without asking herdr; else the
// caller's pane, as FindCallerPane confirms it.
func TestSelectorFor(t *testing.T) {
	t.Parallel()
	lineage := report.ReadLineage(5000, func(int) (report.Stat, error) { return report.Stat{PPID: 1, Start: 40}, nil })
	pane := report.Pane{SocketPath: "unused", PaneID: "w1:p1", Lineage: lineage}
	failing := paneFinder{failing: herdr.ErrAPI}
	got, err := workforce.SelectorFor(t.Context(), failing, "ha", pane)
	require.NoError(t, err, "herdr is not asked")
	assert.Equal(t, workforce.Selector{Project: "ha"}, got)
	_, err = workforce.SelectorFor(t.Context(), failing, "", pane)
	require.ErrorIs(t, err, workforce.ErrHerdr)
	ours := paneFinder{panes: map[string]herdr.ProcessInfo{"w1:p1": {PaneID: "w1:p1", ShellPID: 5000}}}
	got, err = workforce.SelectorFor(t.Context(), ours, "", pane)
	require.NoError(t, err)
	assert.Equal(t, workforce.Selector{CallerPane: "w1:p1"}, got)
}

// TestStatusFailsWhenHerdrDoes: a herdr list that fails is ErrHerdr.
func TestStatusFailsWhenHerdrDoes(t *testing.T) {
	t.Parallel()
	for _, method := range []string{"pane.list", "workspace.list", "tab.list", "agent.list"} {
		t.Run(method, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.h.fail[method] = "server_unavailable"

			_, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.ErrorIs(t, err, workforce.ErrHerdr)
			assert.Contains(t, err.Error(), method[:len(method)-len(".list")])
		})
	}
}

// TestStatusGatesALastAgentsCtx: team status gates a member's ctx by the
// poll's last agent starts, as the snapshot is gated (A61): a ctx stamped
// before the pane's agent started is null, one stamped since is the
// member's, and with no starts at all it counts, as before.
func TestStatusGatesALastAgentsCtx(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	w := f.worker(t, "ha-coder-1", "coder")
	start := time.Date(2026, 10, 23, 5, 0, 0, 0, time.UTC)
	f.h.mu.Lock()
	terminal := f.h.pane(w.PaneID).terminal
	f.h.mu.Unlock()
	memberAt := func(at time.Time) workforce.Member {
		t.Helper()
		f.h.setPane(w.PaneID, func(p *fakePane) {
			p.tokens = map[string]string{
				report.CtxKey: "70", report.CtxAtKey: report.FormatModelAt(at),
				"item": "task", "item_at": report.FormatStageAt(at),
				"stage": "review", "stage_at": report.FormatStageAt(at),
			}
		})
		got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
		require.NoError(t, err)
		require.Len(t, got.Groups[0].Members, 1)
		return got.Groups[0].Members[0]
	}
	require.NotNil(t, memberAt(start.Add(-time.Hour)).Ctx, "no starts: counted, as before")

	f.svc.Starts = &team.StartClock{}
	f.svc.Starts.Observe(team.Model{Projects: []team.Project{{Groups: []team.Group{{Workers: []team.Worker{
		{Pane: team.Pane{ID: w.PaneID, TerminalID: terminal}},
	}}}}}}, map[string]time.Time{w.PaneID: start})
	old := memberAt(start.Add(-time.Hour))
	assert.Empty(t, old.Item)
	assert.Empty(t, old.Stage)
	assert.Nil(t, old.StageAt)
	assert.Nil(t, old.Ctx, "the last agent's 70%")
	got := memberAt(start.Add(time.Second))
	require.NotNil(t, got.Ctx)
	assert.Equal(t, 70, *got.Ctx)
	assert.Equal(t, "task", got.Item)
	assert.Equal(t, "review", got.Stage)

	// A reissued pane ID on a different terminal cannot borrow this start.
	f.svc.Starts.Observe(team.Model{Projects: []team.Project{{Boss: []team.Worker{
		{Pane: team.Pane{ID: w.PaneID, TerminalID: "other"}},
	}}}}, map[string]time.Time{w.PaneID: start})
	other := memberAt(start.Add(-time.Hour))
	assert.Equal(t, "task", other.Item)
	assert.Equal(t, "review", other.Stage)
}

// TestFixtureWorkerUsesTheConfiguredKind pins the fixture itself: worker
// follows the group's launch, while workerAs explicitly overrides it.
func TestFixtureWorkerUsesTheConfiguredKind(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		config, group, override, want string
	}{
		"default coder":    {config: teamConfig, group: "coder", want: "claude"},
		"default review":   {config: teamConfig, group: "review", want: "codex"},
		"configured coder": {config: teamConfig + "\n[projects.herdr-agentisan.groups.coder.agent]\ncommand = [\"codex\"]\n", group: "coder", want: "codex"},
		"configured QA":    {config: teamConfig + "\n[projects.herdr-agentisan.groups.qa.agent]\ncommand = [\"codex\"]\n", group: "qa", want: "codex"},
		"explicit Codex":   {config: teamConfig, group: "coder", override: "codex", want: "codex"},
		"explicit Claude":  {config: teamConfig, group: "review", override: "claude", want: "claude"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tc.config)
			id := "ha-" + tc.group + "-1"
			var w worker
			if tc.override == "" {
				w = f.worker(t, id, tc.group)
			} else {
				w = f.workerAs(t, id, tc.group, tc.override)
			}
			f.h.mu.Lock()
			p := f.h.pane(w.PaneID)
			if assert.NotNil(t, p) {
				assert.Equal(t, tc.want, p.agent, "the actual fixture pane follows the configured kind or explicit override")
			}
			f.h.mu.Unlock()
		})
	}
}

func TestStatusSuggestsSmallerProvider(t *testing.T) {
	t.Parallel()
	f := newFixture(t, mixedConfig)
	starting := f.h.addTab(f.ws, "ha-coder-1", "", "unknown")
	f.bindRow(t, "ha-coder-1", "coder", starting)
	f.exec(t, "UPDATE workers SET provider = 'claude', status = 'starting' WHERE logical_id = ?", "ha-coder-1")
	f.h.addTab(f.ws, "ha-qa-1", "claude", "idle")
	switched := f.workerAs(t, "ha-coder-2", "coder", "codex")
	f.exec(t, "UPDATE workers SET provider = 'claude' WHERE logical_id = ?", switched.ID)
	f.h.addTab(f.ws, "ha-coder-3", "", "unknown")
	f.h.addTab(f.ws, "ha-design-1", "other", "working")
	f.bindRow(t, "ha-qa-2", "qa", "gone")

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	line := string(statusFields(t, got)["provider_advice"])
	require.Contains(t, line, "Workers — Claude 2, Codex 1, unknown 1")
	require.Contains(t, line, "Weekly left — Claude unknown, Codex unknown")
	require.Contains(t, line, "Suggest Codex next because it has fewer workers")
}

func TestStatusFixedProviderRoles(t *testing.T) {
	t.Parallel()
	for group, agent := range map[string]string{"review": "codex", "debugger": "claude"} {
		t.Run(group, func(t *testing.T) {
			f := newFixture(t, `schema_version = 1
[projects.herdr-agentisan]
repo = "REPO"
short = "ha"
layout = "tabs"
[projects.herdr-agentisan.groups.`+group+`]
workers = 1
slots = 2
`)
			f.h.addTab(f.ws, "ha-"+group+"-1", agent, "working")
			got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
			require.NoError(t, err)
			assert.Contains(t, got.ProviderAdvice, "Review runs on Codex only. The debugger runs on Claude only.")
			assert.NotContains(t, got.ProviderAdvice, "Suggest")
		})
	}
}

func TestStatusUnconfiguredGroupOffersNoProviderChoice(t *testing.T) {
	t.Parallel()
	f := newFixture(t, `schema_version = 1
[projects.herdr-agentisan]
repo = "REPO"
short = "ha"
layout = "tabs"
[projects.herdr-agentisan.groups.review]
workers = 1
slots = 2
`)
	f.h.addTab(f.ws, "ha-coder-1", "claude", "working")

	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	assert.Contains(t, got.ProviderAdvice, "Workers — Claude 1, Codex 0, unknown 0")
	assert.NotContains(t, got.ProviderAdvice, "worker spawn --provider")
	assert.NotContains(t, got.ProviderAdvice, "Suggest")
}

func TestStatusSaysWhichMailWaits(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"shared name", "pending handoff", "renamed boss", "private refusal", "unknown reason"} {
		t.Run(scenario, func(t *testing.T) {
			config := teamConfig
			if scenario == "renamed boss" {
				config = strings.Replace(config, `short = "ha"`, `short = "new"`, 1)
			}
			f := newFixture(t, config)
			ctx := t.Context()
			w := f.worker(t, "ha-coder-1", "coder")
			now := time.Now().UTC()
			f.svc.Now = func() time.Time { return now }
			to := store.Address{Kind: store.KindWorker, ID: w.ID}
			from := store.Address{Kind: store.KindBoss, ID: "ha-boss"}
			m, err := f.st.Send(ctx, to, from, "private payload", now)
			require.NoError(t, err)
			reason := "no attempt recorded"
			switch scenario {
			case "shared name":
				f.h.addTab(f.ws, w.ID, "claude", "idle")
			case "pending handoff":
				_, err = f.st.BeginHandoff(ctx, w.ID, "w10:p98", "term_next", now)
				require.NoError(t, err)
				reason = "handoff pending"
			case "renamed boss":
				f.h.setPane(f.boss, func(p *fakePane) { p.name = "new-boss" })
			case "private refusal", "unknown reason":
				_, ok, err := f.st.Claim(ctx, to, now)
				require.NoError(t, err)
				require.True(t, ok)
				detail := "herdr agent.prompt: agent_blocked: " + m.Body
				reason = "agent_blocked"
				if scenario == "unknown reason" {
					detail = "unknown error: " + m.Body
					reason = "prompt not sent"
				}
				require.NoError(t, f.st.Requeue(ctx, m.ID, detail, now))
			}
			fresh, err := f.svc.Status(ctx, workforce.StatusRequest{})
			require.NoError(t, err)
			assert.NotContains(t, statusFields(t, fresh), "waiting_mail")
			now = now.Add(2 * time.Minute)
			got, err := f.svc.Status(ctx, workforce.StatusRequest{})
			require.NoError(t, err)
			assert.Equal(t, fresh.Warnings, got.Warnings)
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			assert.NotContains(t, string(raw), m.Body)
			want := `[{"worker":"ha-coder-1","count":1,"oldest_id":"` + m.ID + `","since":"` + m.CreatedAt.Format(time.RFC3339Nano) + `","reason":"` + reason + `"}]`
			assert.JSONEq(t, want, string(statusFields(t, got)["waiting_mail"]))
		})
	}
}

func TestStatusManyWaitingWorkers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.exec(t, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1000)
		INSERT INTO workers(logical_id, project, grp, pane_id, generation, status, created_at, terminal_id)
		SELECT 'ha-coder-'||i, 'herdr-agentisan', 'coder', 'w10:p'||(100+i), 0, 'lost', 0, 'term_'||i FROM n`)
	f.exec(t, `INSERT INTO messages(id,recipient_kind,recipient,project,generation,sender_kind,sender,body,created_at,updated_at,reason)
		SELECT printf('%026d',rowid), 'worker', logical_id, project, generation, 'boss','ha-boss', 'private', 0, 0, printf('%0512d',rowid)
		FROM workers`)
	got, err := f.svc.Status(t.Context(), workforce.StatusRequest{})
	require.NoError(t, err)
	raw, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Less(t, len(raw), 1<<20, "ordinary daemon reply limit")
	var rows []json.RawMessage
	require.NoError(t, json.Unmarshal(statusFields(t, got)["waiting_mail"], &rows))
	assert.Len(t, rows, 1000)
}
