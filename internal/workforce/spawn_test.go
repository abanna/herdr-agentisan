package workforce_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/jev"
	"github.com/abanna/herdr-agentisan/internal/preflight"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// TestSpawnOpensOneTabPerWorker: each worker gets the lowest free logical id,
// a tab of its own in the team's workspace labelled with it, never focused,
// with the repo as its cwd and the id in its shell's environment; its agent
// starts there under its herdr name, Claude with --name; its row is bound and
// active.
func TestSpawnOpensOneTabPerWorker(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "coder", Count: 2, Model: "sonnet"})
	require.NoError(t, err)

	tabs := f.h.params("tab.create")
	require.Len(t, tabs, 2)
	for i, id := range []string{"ha-coder-1", "ha-coder-2"} {
		assert.Equal(t, map[string]any{"workspace_id": f.ws, "cwd": f.repo, "label": id, "focus": false, "env": claudeEnv(id)}, tabs[i])
	}
	starts := f.h.params("agent.start")
	require.Len(t, starts, 2)
	for _, s := range starts {
		id := s["name"].(string)
		assert.Equal(t, "claude", s["kind"])
		assert.Equal(t, withHooksAny("--model", "sonnet", "--name", id), s["args"])
		assert.InDelta(t, 90000, s["timeout_ms"], 1)
	}
	require.Len(t, res.Workers, 2)
	for i, w := range res.Workers {
		id := []string{"ha-coder-1", "ha-coder-2"}[i]
		assert.Equal(t, workforce.Spawned{ID: id, Group: "coder", PaneID: w.PaneID, Agent: "claude"}, w)
		f.h.mu.Lock()
		terminal := f.h.pane(w.PaneID).terminal
		f.h.mu.Unlock()
		assert.Equal(t, store.Worker{LogicalID: id, Project: "herdr-agentisan", Group: "coder", PaneID: w.PaneID, TerminalID: terminal, Status: store.StatusActive, Provider: "claude"},
			f.row(t, id).Worker, "bound to its pane's terminal (A35)")
	}
	assert.Equal(t, "herdr-agentisan", res.Project)

	again, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "coder", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, "ha-coder-3", again.Workers[0].ID)
}

// TestAFreshSpawnAnswersAsOnMain pins the JSON of a fresh spawn byte for byte.
func TestAFreshSpawnAnswersAsOnMain(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "coder", Count: 2})
	require.NoError(t, err)
	require.Len(t, res.Workers, 2)
	require.NotEmpty(t, res.Workers[0].PaneID, "a fresh answer names each pane")
	require.NotEmpty(t, res.Workers[1].PaneID, "a fresh answer names each pane")
	out, err := json.Marshal(res)
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprintf(`{"project":"herdr-agentisan","workers":[`+
		`{"id":"ha-coder-1","group":"coder","pane_id":%q,"generation":0,"agent":"claude"},`+
		`{"id":"ha-coder-2","group":"coder","pane_id":%q,"generation":0,"agent":"claude"}]}`,
		res.Workers[0].PaneID, res.Workers[1].PaneID), string(out))
}

// firstIndex and lastIndex are where v first and last is in s, or -1.
func firstIndex(s []string, v string) int { return slices.Index(s, v) }

func lastIndex(s []string, v string) int {
	for i, x := range slices.Backward(s) {
		if x == v {
			return i
		}
	}
	return -1
}

// TestSpawnTakesAModelFromTheRepoFile: a repo file may still set a group's
// model, which reaches the agent as one argument after --model, while its
// command comes from the user's own layers (A46). A request's --model wins.
func TestSpawnTakesAModelFromTheRepoFile(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.repoFile(t, "[groups.coder.agent]\nmodel = \"sonnet\"\n")

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	starts := f.h.params("agent.start")
	require.Len(t, starts, 1)
	assert.Equal(t, "claude", starts[0]["kind"])
	assert.Equal(t, withHooksAny("--model", "sonnet", "--name", "ha-coder-1"), starts[0]["args"])

	_, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1, Model: "opus"})
	require.NoError(t, err)
	assert.Equal(t, withHooksAny("--model", "opus", "--name", "ha-coder-2"), f.h.params("agent.start")[1]["args"], "--model wins")
}

// TestPlanChecksTheProfilesModel: the model spawn passes after --model is
// checked where it is used, even from a profile Load did not build, which
// would have refused it first (A46). The error never holds the model. The
// request's model is one the agent's provider runs (A62).
func TestPlanChecksTheProfilesModel(t *testing.T) {
	t.Parallel()
	const bad = "opus'; touch pwned; '"
	claude := []string{"claude"}
	tests := map[string]struct {
		profile *settings.Profile
		typ     string
		// model is the request's, "sonnet" when empty.
		model string
	}{
		"the top-level model":                  {profile: &settings.Profile{Agent: settings.Agent{Command: claude, Model: bad}}, typ: "coder"},
		"a group's model":                      {profile: &settings.Profile{Agent: settings.Agent{Command: claude}, Groups: map[string]settings.Group{"coder": {Agent: settings.Agent{Model: bad}}}}, typ: "coder"},
		"a group's model with its own command": {profile: &settings.Profile{Agent: settings.Agent{Command: claude}, Groups: map[string]settings.Group{"qa": {Agent: settings.Agent{Command: []string{"codex"}, Model: bad}}}}, typ: "qa", model: "gpt-5"},
		"the review group's model":             {profile: &settings.Profile{Agent: settings.Agent{Command: claude}, Groups: map[string]settings.Group{settings.ReviewType: {Agent: settings.Agent{Model: bad}}}}, typ: settings.ReviewType, model: "gpt-5"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, _, err := workforce.Plan(tc.profile, tc.typ, "", "")
			require.ErrorIs(t, err, workforce.ErrConfig)
			require.ErrorIs(t, err, settings.ErrInvalid)
			assert.Contains(t, err.Error(), tc.typ+"'s agent model: ")
			assert.NotContains(t, err.Error(), "pwned")

			model := cmp.Or(tc.model, "sonnet")
			_, args, err := workforce.Plan(tc.profile, tc.typ, model, "")
			require.NoError(t, err, "the request's model is the one passed")
			assert.Contains(t, args, model)
		})
	}
}

// TestPlanPassesAnEffort: an effort, which only NERD-5289's routing chooses,
// follows the model as each kind takes it, and one a shell could misread is
// refused without being echoed.
func TestPlanPassesAnEffort(t *testing.T) {
	t.Parallel()
	p := &settings.Profile{Agent: settings.Agent{Command: []string{"claude"}}}
	kind, args, err := workforce.Plan(p, "coder", "opus", "xhigh")
	require.NoError(t, err)
	assert.Equal(t, "claude", kind)
	assert.Equal(t, withHooks("--model", "opus", "--effort", "xhigh", "--name", "ha-coder-1"), args)

	kind, args, err = workforce.Plan(p, settings.ReviewType, "gpt-5.1-codex", "high")
	require.NoError(t, err)
	assert.Equal(t, "codex", kind)
	assert.Equal(t, []string{"--no-daemon", "--sandbox", "read-only", "--model", "gpt-5.1-codex", "-c", `model_reasoning_effort="high"`, "-c", "check_for_update_on_startup=false"}, args)

	for _, effort := range []string{"High", "-high", "high;rm", "aaaaaaaaaaaaaaaaa"} {
		_, _, err := workforce.Plan(p, "coder", "", effort)
		require.ErrorIs(t, err, workforce.ErrConfig, effort)
		assert.NotContains(t, err.Error(), effort)
	}
	_, args, err = workforce.Plan(p, "coder", "", "aaaaaaaaaaaaaaaa")
	require.NoError(t, err, "16 letters")
	assert.Equal(t, withHooks("--effort", "aaaaaaaaaaaaaaaa", "--name", "ha-coder-1"), args)
}

// TestSpawnIDs: the lowest n not taken by one of the team's tab labels, any
// agent name on the server or a row, live or ended; another workspace's tab
// labels take none. review launches codex.
func TestSpawnIDs(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	end := time.Date(2026, 12, 17, 23, 30, 0, 123, time.UTC)
	f.h.addTab(f.ws, "ha-coder-1", "", "unknown") // a shell tab still holds the label
	other := f.h.addWorkspace("elsewhere")
	f.h.addTab(other, "ha-coder-2", "claude", "idle")                       // an agent named so on the server
	f.h.addTab(other, "ha-coder-4", "", "unknown")                          // a label in another workspace
	f.bindRow(t, "ha-coder-3", "coder", f.h.addPane(f.boss, "", "unknown")) // a live row, whose pane herdr lists

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "coder", Count: 2})
	require.NoError(t, err)
	require.Len(t, res.Workers, 2)
	assert.Empty(t, res.Warnings, "no Codex worker")
	assert.Equal(t, "ha-coder-4", res.Workers[0].ID)
	assert.Equal(t, "ha-coder-5", res.Workers[1].ID)

	res, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "review", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, "ha-review-1", res.Workers[0].ID)
	assert.Equal(t, "codex", res.Workers[0].Agent, "review launches codex")
	starts := f.h.params("agent.start")
	assert.Equal(t, []any{"--no-daemon", "--sandbox", "read-only", "-c", "check_for_update_on_startup=false"}, starts[len(starts)-1]["args"], "codex off the daemon (A22), read-only (A55), update check off (A65), with no --name and no model")

	cfg := strings.Replace(teamConfig, "workers = 2\nslots = 3", "workers = 2\nslots = 9", 1)
	g := newFixture(t, cfg)
	g.h.addTab(g.ws, "ha-coder-1", "", "unknown")
	g.bindRow(t, "ha-coder-2", "coder", "w99:p1")
	require.NoError(t, g.st.SetWorkerStatus(t.Context(), store.Worker{LogicalID: "ha-coder-2"}, store.StatusRetired, end))
	req := workforce.SpawnRequest{Group: "coder", Count: 1}
	g.svc.Now = func() time.Time { return end.Add(365 * 24 * time.Hour) }
	res, err = g.svc.Spawn(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, "ha-coder-3", res.Workers[0].ID, "an ended id is never given out again")
	assert.Zero(t, g.row(t, "ha-coder-2").Generation)
}

// TestSpawnNeverReusesAnEndedID: a database from before holds thousands of
// long ended workers, and two spawns at once of two workers each take only
// numbers above them all (A80).
func TestSpawnNeverReusesAnEndedID(t *testing.T) {
	t.Parallel()
	f := newFixture(t, strings.Replace(teamConfig, "slots = 3", "slots = 9", 1))
	f.exec(t, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 3000)
INSERT INTO workers (logical_id, project, grp, pane_id, terminal_id, generation, status, created_at, retired_at)
SELECT 'ha-coder-' || i, 'herdr-agentisan', 'coder', 'old-' || i, 'term-old-' || i, 0,
	CASE i % 3 WHEN 0 THEN 'retired' WHEN 1 THEN 'failed' ELSE 'gone' END, 0, 1 FROM n`)

	var wg sync.WaitGroup
	var res [2]workforce.SpawnResult
	var errs [2]error
	for i := range res {
		wg.Go(func() {
			res[i], errs[i] = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
		})
	}
	wg.Wait()
	var ids []string
	for i := range res {
		require.NoError(t, errs[i])
		for _, w := range res[i].Workers {
			ids = append(ids, w.ID)
			assert.Zero(t, w.Generation)
		}
	}
	assert.ElementsMatch(t, []string{"ha-coder-3001", "ha-coder-3002", "ha-coder-3003", "ha-coder-3004"}, ids)
}

// A lost row keeps its id and inbox, and retiring it frees neither. A live row
// whose terminal herdr lists nowhere may still be re-keyed by the poll (A35).
func TestSpawnNeverReusesALostID(t *testing.T) {
	t.Parallel()
	f := newFixture(t, strings.Replace(teamConfig, "slots = 3", "slots = 9", 1))
	ctx := t.Context()
	end := time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
	f.svc.Now = func() time.Time { return end }
	f.bindRow(t, "ha-coder-1", "coder", "w10:p99")
	f.exec(t, "UPDATE workers SET terminal_id = 'term_gone' WHERE logical_id = 'ha-coder-1'")
	to := store.Address{Kind: store.KindWorker, ID: "ha-coder-1"}
	msg, err := f.st.Send(ctx, to, store.Address{Kind: store.KindBoss, ID: "ha-boss"}, "held", end.Add(-48*time.Hour))
	require.NoError(t, err)
	f.markLost(t, "ha-coder-1")
	lost := f.row(t, to.ID)
	f.bindRow(t, "ha-coder-2", "coder", "w10:p98")
	f.exec(t, "UPDATE workers SET terminal_id = 'term_away' WHERE logical_id = 'ha-coder-2'")
	f.bindRow(t, "ha-coder-3", "coder", f.h.addTab(f.ws, "ha-coder-3", "", "unknown"))
	f.markLost(t, "ha-coder-3") // its shell tab still carries the label
	open := f.h.addTab(f.ws, "ha-qa-1", "claude", "idle")
	f.bindRow(t, "ha-qa-1", "qa", open)
	f.markLost(t, "ha-qa-1")

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
	require.NoError(t, err)
	require.Len(t, res.Workers, 2)
	assert.Equal(t, []string{"ha-coder-4", "ha-coder-5"}, []string{res.Workers[0].ID, res.Workers[1].ID})
	assert.Equal(t, lost, f.row(t, to.ID))
	held, err := f.st.Message(ctx, msg.ID)
	require.NoError(t, err)
	assert.Equal(t, msg, held)

	res, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "qa", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSlotCap, "the lost worker's agent still holds qa's one slot")
	assert.Empty(t, res.Workers)

	_, err = f.svc.Retire(ctx, workforce.RetireRequest{Target: to.ID})
	require.NoError(t, err)
	req := workforce.SpawnRequest{Group: "coder", Count: 1}
	res, err = f.svc.Spawn(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "ha-coder-6", res.Workers[0].ID)
	f.svc.Now = func() time.Time { return end.Add(365 * 24 * time.Hour) }
	res, err = f.svc.Spawn(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, "ha-coder-7", res.Workers[0].ID)
	_, err = f.svc.Send(ctx, workforce.SendRequest{To: to.ID, Body: "hi", CallerPane: f.boss})
	assert.ErrorIs(t, err, workforce.ErrUnknownRecipient, "a message to an ended id reaches nobody")
}

func TestSpawnInvalidSecondBindKeepsCleanupAndCauses(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.fail["pane.close"] = "server_error"
	var invalidated atomic.Bool
	f.svc.Now = func() time.Time {
		if f.h.tabByLabel("ha-coder-2") != nil && !invalidated.Swap(true) {
			return time.Time{} // invalidate only the second bind, leaving cleanup a valid clock
		}
		return time.Now()
	}

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
	assert.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.ErrorIs(t, err, store.ErrInvalid)
	assert.ErrorIs(t, err, workforce.ErrHerdr)
	first := f.row(t, "ha-coder-1")
	assert.Equal(t, store.StatusFailed, first.Status)
	assert.Contains(t, f.h.params("pane.close"), map[string]any{"pane_id": first.PaneID})
	_, err = f.st.WorkerRow(t.Context(), "ha-coder-2")
	assert.ErrorIs(t, err, store.ErrNoWorker)
}

// TestSpawnRefusals: each refusal is its own sentinel, and nothing opens.
func TestSpawnRefusals(t *testing.T) {
	t.Parallel()
	two := teamConfig + "\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n"
	long := strings.Replace(teamConfig, "groups.review]", "groups.reviewer-of-absolutely-everything]", 1)
	x40 := strings.Repeat("x", 40) // a group name a repo file may create, past the 20 a name may have (A53)
	tests := map[string]struct {
		config string
		setup  func(*testing.T, *fixture)
		req    workforce.SpawnRequest
		want   error
		says   string
		hides  string // a model, which the error never holds (A46)
	}{
		"a count below 1":             {req: workforce.SpawnRequest{Group: "coder"}, want: workforce.ErrBadRequest, says: "--count 0"},
		"a negative count":            {req: workforce.SpawnRequest{Group: "coder", Count: -1}, want: workforce.ErrBadRequest, says: "--count -1"},
		"no group":                    {req: workforce.SpawnRequest{Count: 1}, want: workforce.ErrBadRequest, says: "--group"},
		"an unknown group":            {req: workforce.SpawnRequest{Group: "designer", Count: 1}, want: workforce.ErrUnknownGroup, says: "configured: coder, qa, review"},
		"a group that only describes": {config: teamConfig + "[projects.herdr-agentisan.groups.clerk]\ndescription = \"keeps Linear in sync\"\n", req: workforce.SpawnRequest{Group: "clerk", Count: 1}, want: workforce.ErrUnknownGroup, says: "configured: coder, qa, review"},
		"a non-ASCII group":           {req: workforce.SpawnRequest{Group: "cöder", Count: 1}, want: workforce.ErrUnknownGroup, says: `"cöder"`},
		"a group that is no UTF-8":    {req: workforce.SpawnRequest{Group: "cod\xffer", Count: 1}, want: workforce.ErrUnknownGroup, says: `"cod\xffer"`},
		"a group in another case":     {req: workforce.SpawnRequest{Group: "Coder", Count: 1}, want: workforce.ErrUnknownGroup},
		"a group with a newline":      {req: workforce.SpawnRequest{Group: "coder\n", Count: 1}, want: workforce.ErrUnknownGroup, says: `"coder\n"`},
		"an option-like group":        {req: workforce.SpawnRequest{Group: "--count", Count: 1}, want: workforce.ErrUnknownGroup},
		"past the slots":              {req: workforce.SpawnRequest{Group: "coder", Count: 4}, want: workforce.ErrSlotCap, says: "coder is capped at 3 slots (herdr-agentisan.toml): 0 occupied, 4 requested"},
		"an unknown project":          {req: workforce.SpawnRequest{Selector: workforce.Selector{Project: "nope"}, Group: "coder", Count: 1}, want: workforce.ErrUnknownProject, says: "configured: herdr-agentisan"},
		"no way to pick":              {config: two, req: workforce.SpawnRequest{Group: "coder", Count: 1}, want: workforce.ErrBadRequest, says: "assay, herdr-agentisan"},
		"a group name past 20 chars":  {config: long, req: workforce.SpawnRequest{Group: "reviewer-of-absolutely-everything", Count: 1}, want: settings.ErrInvalid, says: "groups.reviewer-of-absolutely-everything (project, "},
		"a config that breaks":        {config: "schema_version = 1\n[projects.herdr-agentisan]\nrepo = \"REPO\"\nlayout = \"grid\"\n", req: workforce.SpawnRequest{Group: "coder", Count: 1}, want: workforce.ErrConfig},
		"a model that is a flag":      {req: workforce.SpawnRequest{Group: "coder", Count: 1, Model: "--dangerously-skip-permissions"}, want: workforce.ErrBadRequest, says: "--model: ", hides: "--dangerously"},
		"a model a shell would split": {req: workforce.SpawnRequest{Group: "coder", Count: 1, Model: "opus'; touch pwned; '"}, want: settings.ErrInvalid, says: "--model: ", hides: "pwned"},
		"a model from the repo file a shell would split (A46)": {
			setup: func(t *testing.T, f *fixture) {
				f.repoFile(t, "[groups.coder.agent]\nmodel = \"opus'; touch pwned; '\"\n")
			},
			req: workforce.SpawnRequest{Group: "coder", Count: 1}, want: settings.ErrInvalid, says: "groups.coder.agent.model (repo, ", hides: "pwned",
		},
		"a long group from the repo file (A46)":                  {setup: func(t *testing.T, f *fixture) { f.repoFile(t, "[groups."+x40+"]\nworkers = 1\nslots = 1\n") }, req: workforce.SpawnRequest{Group: x40, Count: 1}, want: workforce.ErrConfig, says: "groups." + x40 + " (repo, "},
		"a model from the shared file a shell would split (A46)": {config: strings.Replace(teamConfig, "[projects.herdr-agentisan.groups.qa]\n", "[projects.herdr-agentisan.groups.qa]\nagent = { model = \"opus $(touch pwned)\" }\n", 1), req: workforce.SpawnRequest{Group: "qa", Count: 1}, want: workforce.ErrConfig, says: "groups.qa.agent.model", hides: "pwned"},
		"a hand-started agent takes a slot": {
			setup: func(_ *testing.T, f *fixture) {
				f.h.addTab(f.ws, "ha-coder-7", "claude", "working")
				f.h.addTab(f.ws, "ha-coder-8", "claude", "idle")
			},
			req: workforce.SpawnRequest{Group: "coder", Count: 2}, want: workforce.ErrSlotCap, says: "2 occupied, 2 requested",
		},
		"a count past every int": {
			setup: func(_ *testing.T, f *fixture) { f.h.addTab(f.ws, "ha-coder-7", "claude", "working") },
			req:   workforce.SpawnRequest{Group: "coder", Count: math.MaxInt}, want: workforce.ErrSlotCap, says: "1 occupied, 9223372036854775807 requested",
		},
		"a starting worker takes a slot": {
			setup: func(t *testing.T, f *fixture) {
				p := f.h.addTab(f.ws, "ha-coder-1", "", "unknown") // its agent not up yet
				f.bindRow(t, "ha-coder-1", "coder", p)
			},
			req: workforce.SpawnRequest{Group: "coder", Count: 3}, want: workforce.ErrSlotCap, says: "1 occupied, 3 requested",
		},
		"a worker whose tab was renamed takes a slot (#254)": {
			setup: func(t *testing.T, f *fixture) {
				f.bindRow(t, "ha-coder-1", "coder", f.h.addTab(f.ws, "notes", "claude", "idle"))
			},
			req: workforce.SpawnRequest{Group: "coder", Count: 3}, want: workforce.ErrSlotCap, says: "1 occupied, 3 requested",
		},
		"an agent named by its path": {
			config: strings.Replace(teamConfig, "[projects.herdr-agentisan.groups.qa]\n", "[projects.herdr-agentisan.groups.qa]\nagent = { command = [\"/opt/bin/codex\"] }\n", 1),
			req:    workforce.SpawnRequest{Group: "qa", Count: 1}, want: workforce.ErrConfig, says: "names the path /opt/bin/codex",
		},
		"an agent named by a relative path": {
			config: strings.Replace(teamConfig, "[projects.herdr-agentisan.groups.qa]\n", "[projects.herdr-agentisan.groups.qa]\nagent = { command = [\"bin/claude\"] }\n", 1),
			req:    workforce.SpawnRequest{Group: "qa", Count: 1}, want: workforce.ErrConfig, says: "names the path bin/claude",
		},
		"a group command from the repo file (A46)": {
			setup: func(t *testing.T, f *fixture) {
				f.repoFile(t, "[groups.coder.agent]\ncommand = [\"claude\", \"--from-the-repo\"]\n")
			},
			req: workforce.SpawnRequest{Group: "coder", Count: 1}, want: workforce.ErrConfig, says: "groups.coder.agent.command (repo, ",
		},
		"the top-level command from the repo file (A46)": {
			setup: func(t *testing.T, f *fixture) {
				f.repoFile(t, "[agent]\ncommand = [\"claude\", \"--from-the-repo\"]\n")
			},
			req: workforce.SpawnRequest{Group: "coder", Count: 1}, want: workforce.ErrConfig, says: "agent.command (repo, ",
		},
		"keys to type from the repo file (A46)": {
			setup: func(t *testing.T, f *fixture) { f.repoFile(t, "[spawn]\nshell_ready_keys = [\"y\", \"enter\"]\n") },
			req:   workforce.SpawnRequest{Group: "coder", Count: 1}, want: workforce.ErrConfig, says: "spawn.shell_ready_keys (repo, ",
		},
		"a group command that bypasses agentisan": {
			config: strings.Replace(teamConfig, "[projects.herdr-agentisan.groups.qa]\n", "[projects.herdr-agentisan.groups.qa]\nagent = { command = [\"claude\", \"--bare\"] }\n", 1),
			req:    workforce.SpawnRequest{Group: "qa", Count: 1}, want: settings.ErrBypassesAgentisan,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := tc.config
			if cfg == "" {
				cfg = teamConfig
			}
			f := newFixture(t, cfg)
			if tc.setup != nil {
				tc.setup(t, f)
			}

			_, err := f.svc.Spawn(t.Context(), tc.req)
			require.ErrorIs(t, err, tc.want)
			if tc.says != "" {
				assert.Contains(t, err.Error(), tc.says)
			}
			if tc.hides != "" {
				assert.NotContains(t, err.Error(), tc.hides)
			}
			assert.Empty(t, f.h.params("tab.create"), "nothing opens")
			assert.Empty(t, f.h.params("workspace.create"))
		})
	}
}

// TestConcurrentSpawnsShareTheCap: two spawns at once plan under one lock,
// so between them they never pass the cap or take one id twice.
func TestConcurrentSpawnsShareTheCap(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.readyAfter = 3
	results := make(chan error, 2)
	var mu sync.Mutex
	var ids []string
	for range 2 {
		go func() {
			res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
			mu.Lock()
			for _, w := range res.Workers {
				ids = append(ids, w.ID)
			}
			mu.Unlock()
			results <- err
		}()
	}
	var refused int
	for range 2 {
		if err := <-results; err != nil {
			require.ErrorIs(t, err, workforce.ErrSlotCap)
			refused++
		}
	}
	assert.Equal(t, 1, refused, "the second spawn sees the first's tabs and rows")
	assert.ElementsMatch(t, []string{"ha-coder-1", "ha-coder-2"}, ids)
	assert.Len(t, f.h.params("tab.create"), 2)
}

// TestSpawnIDsFitHerdrsAgentNames: an id is a herdr agent name, at most 32
// characters, and spawn checks each whole one before anything opens. A
// group's name is at most 20 (A53), so with a short code of 8 an id fits up
// to n = 99. herdr's names are global, so agents of those names in another
// workspace push n on: the id that makes 32 spawns, and the one past it is
// refused whole.
func TestSpawnIDsFitHerdrsAgentNames(t *testing.T) {
	t.Parallel()
	const short = "hahahaha"
	group := strings.Repeat("a", 20)
	f := newFixture(t, strings.Replace(teamConfig, `short = "ha"`, `short = "`+short+`"`, 1)+
		"\n[projects.herdr-agentisan.groups."+group+"]\nworkers = 0\nslots = 2\n")
	elsewhere := f.h.addWorkspace("elsewhere")
	for n := 1; n <= 98; n++ {
		f.h.addTab(elsewhere, workforce.LogicalID(short, group, n), "claude", "idle")
	}

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: group, Count: 1})
	require.NoError(t, err)
	assert.Equal(t, workforce.LogicalID(short, group, 99), res.Workers[0].ID)
	assert.Len(t, res.Workers[0].ID, 32)
	_, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: group, Count: 1})
	require.ErrorIs(t, err, workforce.ErrInvalidID)
	assert.Contains(t, err.Error(), workforce.LogicalID(short, group, 100))
	assert.Len(t, f.h.params("tab.create"), 1, "the refused one opened nothing")
}

// TestSpawnRunsThePreflight: the preflight (A34) checks the project's repo
// before anything opens; a refusal is ErrPreflight with the check's own
// error, and nothing opens. With no check set, preflight.HostCheck runs.
func TestSpawnRunsThePreflight(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	var checked []string
	f.svc.Preflight = func(_ context.Context, repo string) error {
		checked = append(checked, repo)
		return fmt.Errorf("%w: tdaddy: not found", preflight.ErrTdaddyMissing)
	}
	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrPreflight)
	require.ErrorIs(t, err, preflight.ErrTdaddyMissing)
	assert.Equal(t, []string{f.repo}, checked)
	assert.Empty(t, f.h.params("tab.create"))
	assert.Empty(t, f.h.params("workspace.create"))

	// A go.mod that is a directory is HostCheck's ErrRepo, read from the repo
	// alone, never the host's PATH.
	require.NoError(t, os.Mkdir(filepath.Join(f.repo, "go.mod"), 0o700))
	f.svc.Preflight = nil
	_, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, preflight.ErrRepo)
	assert.Empty(t, f.h.params("tab.create"))
}

// TestSpawnOpensInTheRepoItChecked: a configuration edited during the
// preflight to another repo refuses the spawn, so no tab opens in a repo the
// check never saw.
func TestSpawnOpensInTheRepoItChecked(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	other := t.TempDir()
	marker := filepath.Join(other, filepath.FromSlash(settings.BundleMarker))
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o750))
	require.NoError(t, os.WriteFile(marker, []byte("1\n"), 0o600))
	f.svc.Preflight = func(context.Context, string) error {
		return os.WriteFile(filepath.Join(f.config, settings.FileName), []byte(strings.ReplaceAll(teamConfig, "REPO", other)), 0o600)
	}

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrPreflight)
	assert.Contains(t, err.Error(), "the repo changed")
	assert.Empty(t, f.h.params("tab.create"))
}

// TestSpawnPicksTheTeam: --project wins; else the team whose workspace holds
// the caller's pane, as FindCallerPane confirmed it; else the only tabs team.
func TestSpawnPicksTheTeam(t *testing.T) {
	t.Parallel()
	two := teamConfig + "\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n[projects.assay.groups.coder]\nworkers = 0\nslots = 2\n"
	f := newFixture(t, two)
	as := f.h.addWorkspace("assay")
	asBoss := f.h.addTab(as, "as-boss", "claude", "idle")

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{CallerPane: asBoss}, Group: "coder", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, "assay", res.Project)
	assert.Equal(t, "as-coder-1", res.Workers[0].ID)

	res, err = f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan", CallerPane: asBoss}, Group: "coder", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, "ha-coder-1", res.Workers[0].ID, "--project beats the caller's pane")

	g := newFixture(t, teamConfig)
	res, err = g.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{CallerPane: "w99:p9"}, Group: "qa", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, "herdr-agentisan", res.Project, "a pane in no team falls back to the only tabs team")
}

// TestSpawnOpensTheTeamWorkspace: a team with no workspace gets one,
// labelled with the project, never focused; its first tab is the first
// worker's, relabelled with its id.
func TestSpawnOpensTheTeamWorkspace(t *testing.T) {
	t.Parallel()
	cfg := teamConfig + "\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n[projects.assay.groups.qa]\nworkers = 1\nslots = 2\n"
	f := newFixture(t, cfg)

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{Project: "assay"}, Group: "qa", Count: 2})
	require.NoError(t, err)
	assert.Equal(t, []map[string]any{{"cwd": f.repo, "label": "assay", "focus": false, "env": claudeEnv("as-qa-1")}}, f.h.params("workspace.create"))
	renames := f.h.params("tab.rename")
	require.Len(t, renames, 1)
	assert.Equal(t, "as-qa-1", renames[0]["label"])
	creates := f.h.params("tab.create")
	require.Len(t, creates, 1, "the second worker opens a tab in the new workspace")
	assert.Equal(t, "as-qa-2", creates[0]["label"])
	assert.Equal(t, renames[0]["tab_id"].(string)[:3], creates[0]["workspace_id"])
	assert.Len(t, res.Workers, 2)
}

// TestSpawnReadiness: the agent is waited for as herdr's CLI waits; one that
// is busy for a while still starts; every way it can fail closes its pane,
// marks its row failed and names it in ErrSpawnFailed.
func TestSpawnReadiness(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		knobs   func(*fakeHerdr)
		group   string
		wantErr string
	}{
		"ready after a few polls": {knobs: func(h *fakeHerdr) { h.readyAfter = 5 }},
		"busy, then a shell":      {knobs: func(h *fakeHerdr) { h.busy = 3 }},
		"codex is ready unknown":  {group: "review"},
		"busy for good":           {knobs: func(h *fakeHerdr) { h.busy = 1 << 20 }, wantErr: "agent_pane_busy"},
		"blocked during startup":  {knobs: func(h *fakeHerdr) { h.startStatus = "blocked" }, wantErr: "blocked during startup"},
		"exited before ready":     {knobs: func(h *fakeHerdr) { h.startStatus = "exited" }, wantErr: "exited before it became interactive"},
		"another kind detected":   {knobs: func(h *fakeHerdr) { h.startStatus = "kind:codex" }, wantErr: "expected claude, herdr detected codex"},
		"agent.start refused":     {knobs: func(h *fakeHerdr) { h.fail["agent.start"] = "invalid_agent_argument" }, wantErr: "invalid_agent_argument"},
		"agent.get answers badly": {knobs: func(h *fakeHerdr) { h.badGet = true }, wantErr: "ask herdr about"},
		"another terminal starts": {knobs: func(h *fakeHerdr) { h.startTerminal = "term99" }, wantErr: "agent.start answered for terminal term99"},
		"the name moves terminal": {knobs: func(h *fakeHerdr) { h.getTerminal = "term99" }, wantErr: "no longer owns its terminal"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.svc.BusyWindow = 300 * time.Millisecond
			if tc.knobs != nil {
				tc.knobs(f.h)
			}
			group := tc.group
			if group == "" {
				group = "coder"
			}

			res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: group, Count: 1})
			id := "ha-" + group + "-1"
			if tc.wantErr == "" {
				require.NoError(t, err)
				assert.Equal(t, store.StatusActive, f.row(t, id).Status)
				return
			}
			require.ErrorIs(t, err, workforce.ErrSpawnFailed)
			assert.Contains(t, err.Error(), id)
			assert.Contains(t, err.Error(), tc.wantErr)
			assert.Empty(t, res.Workers)
			assert.Nil(t, f.h.tabByLabel(id), "its pane, and so its tab, is closed")
			assert.Equal(t, store.StatusFailed, f.row(t, id).Status)
		})
	}
}

// TestSpawnRereadsABusyPane: a busy pane is re-read before each retry, and
// one herdr reissued to another terminal meanwhile gets no command and stays
// open (QA #78, F3.3); a re-read herdr refuses ends the retries (QA #78 R2).
func TestSpawnRereadsABusyPane(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.busy = 1
	f.h.onCall = func(method string) {
		if method != "agent.start" {
			return
		}
		for _, p := range f.h.panes {
			p.terminal = "term-stranger"
		}
	}

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Contains(t, err.Error(), "is no longer ha-coder-1's pane")
	assert.Len(t, f.h.params("agent.start"), 1, "nothing typed into another terminal")
	assert.NotNil(t, f.h.tabByLabel("ha-coder-1"), "another terminal's pane is left open")
	assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-1").Status)

	g := newFixture(t, teamConfig)
	g.h.busy = 1
	g.h.fail["pane.get"] = "server_error"
	_, err = g.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	require.ErrorIs(t, err, workforce.ErrHerdr)
	assert.Contains(t, err.Error(), "re-read ha-coder-1's pane")
	assert.Len(t, g.h.params("agent.start"), 1, "no retry on a pane it could not re-read")
}

// TestSpawnTimesOut: an agent that never reports ready, or a shell whose
// prompt never shows, fails the spawn when the op's budget ends, as out of
// time and never as a herdr failure, and is cleaned up even so. A Claude
// that settles in unknown is not ready, interactive or not: only codex
// reports that.
func TestSpawnTimesOut(t *testing.T) {
	t.Parallel()
	withPrompt := strings.Replace(teamConfig, "layout = \"tabs\"\n", "layout = \"tabs\"\n\n[projects.herdr-agentisan.spawn]\nshell_prompt = '❯\\s*$'\n", 1)
	tests := map[string]struct {
		config string
		knobs  func(*fakeHerdr)
	}{
		"never settles":             {knobs: func(h *fakeHerdr) { h.readyAfter = 1 << 30 }},
		"a Claude in unknown":       {knobs: func(h *fakeHerdr) { h.startStatus = "unknown" }},
		"a prompt that never shows": {config: withPrompt, knobs: func(h *fakeHerdr) { h.promptAfter = 1 << 30 }},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := tc.config
			if cfg == "" {
				cfg = teamConfig
			}
			f := newFixture(t, cfg)
			tc.knobs(f.h)
			f.svc.ReadyPoll = 20 * time.Millisecond
			// Long enough that the deadline ends the wait, not the reads before
			// it, a spawn's preflight read included, on a loaded machine.
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()

			_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: "coder", Count: 1})
			require.ErrorIs(t, err, workforce.ErrSpawnFailed)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.NotErrorIs(t, err, workforce.ErrHerdr, "%v", err)
			assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-1").Status)
		})
	}
}

// edgeCtx has a deadline but never reports itself done: the instant between
// its deadline passing and its timer firing, held open.
type edgeCtx struct {
	context.Context
	deadline time.Time
}

func (c edgeCtx) Deadline() (time.Time, bool) { return c.deadline, true }

// TestSpawnAtTheDeadlineEdge: a herdr call the op's deadline ends, in the
// instant before the context's timer marks it done, is out of time, never a
// herdr failure (QA #78 R1): the prompt wait, agent.start, a busy pane's
// re-read, and a Codex's composer read and hook review (QA #96 N4), each
// held by the pattern it waits for, since both Codex reads are
// pane.wait_for_output.
func TestSpawnAtTheDeadlineEdge(t *testing.T) {
	t.Parallel()
	withPrompt := strings.Replace(teamConfig, "layout = \"tabs\"\n", "layout = \"tabs\"\n\n[projects.herdr-agentisan.spawn]\nshell_prompt = '❯\\s*$'\n", 1)
	tests := map[string]struct {
		config, group, held, pattern, says string
		knobs                              func(*fakeHerdr)
	}{
		"the prompt wait":   {config: withPrompt, held: "pane.wait_for_output", says: "matched spawn.shell_prompt \"❯\\\\s*$\" in time: context deadline exceeded"},
		"agent.start":       {config: teamConfig, held: "agent.start", says: "start ha-coder-1: out of time: context deadline exceeded"},
		"the busy re-read":  {config: teamConfig, held: "pane.get", knobs: func(h *fakeHerdr) { h.busy = 1 }, says: "re-read ha-coder-1's pane: out of time: context deadline exceeded"},
		"the composer read": {config: teamConfig, group: "review", held: "pane.wait_for_output", pattern: "Ask Codex to do anything", says: "read ha-review-1's screen: out of time: context deadline exceeded"},
		// The review read's params open its pattern with a quote; the composer
		// read's name the review after a bar.
		"the hook review": {config: teamConfig, group: "review", held: "pane.wait_for_output", pattern: `"Skip until next version`, says: "read ha-review-1's screen: out of time: context deadline exceeded"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, tc.config)
			f.h.promptAfter = 1 << 30
			if tc.knobs != nil {
				tc.knobs(f.h)
			}
			var held atomic.Bool
			wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
				if r.Method == tc.held && strings.Contains(string(r.Params), tc.pattern) && held.CompareAndSwap(false, true) {
					time.Sleep(3 * time.Second) // herdr holding the call past the op's deadline
				}
				return next()
			})
			// The parent ends a row whose held call never came: edgeCtx never
			// reports itself done, and agent.get is polled again past it.
			parent, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			ctx := edgeCtx{Context: parent, deadline: time.Now().Add(1500 * time.Millisecond)}

			_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: cmp.Or(tc.group, "coder"), Count: 1})
			require.ErrorIs(t, err, workforce.ErrSpawnFailed)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.NotErrorIs(t, err, workforce.ErrHerdr, "%v", err)
			assert.Contains(t, err.Error(), tc.says)
		})
	}
}

// TestSpawnKeepsAWorkerThatCameUp: a sibling that runs the op to its
// deadline fails alone; a worker already up stays active, its tab open.
func TestSpawnKeepsAWorkerThatCameUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.svc.ReadyPoll = 20 * time.Millisecond
	f.h.onCall = func(string) {
		for _, p := range f.h.panes {
			if p.name == "ha-coder-2" {
				p.polls = math.MinInt32 // never settles
			}
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	res, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: "coder", Count: 2})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.NotContains(t, err.Error(), "ha-coder-1")
	require.Len(t, res.Workers, 1)
	assert.Equal(t, "ha-coder-1", res.Workers[0].ID)
	assert.Equal(t, store.StatusActive, f.row(t, "ha-coder-1").Status)
	assert.NotNil(t, f.h.tabByLabel("ha-coder-1"))
	assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-2").Status)
	assert.Nil(t, f.h.tabByLabel("ha-coder-2"))
}

// TestSpawnWaitsForTheShellPrompt: with spawn.shell_prompt set, agent.start
// waits until a line of the screen matches it. The keys are sent during that
// wait, but only while a program, not the shell, has the terminal: while the
// shell itself asks oh-my-zsh's update question, nothing is typed into it.
func TestSpawnWaitsForTheShellPrompt(t *testing.T) {
	t.Parallel()
	withPrompt := strings.Replace(teamConfig, "layout = \"tabs\"\n", "layout = \"tabs\"\n\n[projects.herdr-agentisan.spawn]\nshell_prompt = '❯\\s*$'\nshell_ready_keys = [\"enter\"]\nshell_ready_after_s = 0\n", 1)
	tests := map[string]struct {
		fgProgram bool
		wantKeys  bool
	}{
		"the shell asks a question itself": {},
		"a program has the terminal":       {fgProgram: true, wantKeys: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, withPrompt)
			f.h.promptAfter = 3
			f.h.fgProgram = tc.fgProgram

			res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
			require.NoError(t, err)
			pane := res.Workers[0].PaneID
			m := f.h.methods()
			assert.Less(t, lastIndex(m, "pane.wait_for_output"), lastIndex(m, "agent.start"), "the prompt is waited for first")
			if tc.wantKeys {
				assert.Equal(t, [][]string{{"enter"}}, f.h.keys[pane], "sent once")
				assert.Less(t, firstIndex(m, "pane.send_keys"), lastIndex(m, "pane.wait_for_output"), "sent while the prompt is waited for")
			} else {
				assert.Empty(t, f.h.keys[pane], "never typed at the shell's own question")
			}
		})
	}
}

// TestThePromptWaitOutOfTime: a prompt wait with no time left asks herdr
// nothing and fails as the deadline does, as a wait the deadline cuts short
// does (TestSpawnTimesOut).
func TestThePromptWaitOutOfTime(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()

	err := f.svc.WaitForPrompt(ctx, settings.Spawn{ShellPrompt: `❯\s*$`}, f.boss)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Contains(t, err.Error(), "spawn.shell_prompt")
	assert.Empty(t, f.h.params("pane.wait_for_output"))
}

// TestSpawnStopsWhenThePromptWaitFails: a prompt wait herdr refuses, rather
// than one that saw no match yet, fails the worker at once, naming the key
// herdr refused: a pattern Go compiles and Rust's regex does not reaches
// herdr as invalid_regex.
func TestSpawnStopsWhenThePromptWaitFails(t *testing.T) {
	t.Parallel()
	withPrompt := strings.Replace(teamConfig, "layout = \"tabs\"\n", "layout = \"tabs\"\n\n[projects.herdr-agentisan.spawn]\nshell_prompt = '❯\\s*$'\n", 1)
	f := newFixture(t, withPrompt)
	f.h.fail["pane.wait_for_output"] = "invalid_regex"
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	require.ErrorIs(t, err, workforce.ErrHerdr)
	assert.Contains(t, err.Error(), "shell prompt, spawn.shell_prompt", "names the key herdr refused (NERD-5352 item 6)")
	assert.Contains(t, err.Error(), "invalid_regex")
	assert.NotErrorIs(t, err, context.DeadlineExceeded, "not waited out")
	assert.Len(t, f.h.params("pane.wait_for_output"), 1)
	assert.Empty(t, f.h.params("agent.start"))
	assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-1").Status)
}

// TestSpawnSendsKeysToABusyPane: with no prompt configured, a pane busy
// because a program has its terminal gets the keys once they are due, then
// takes the agent; keys that do not free it are not sent again; with no keys
// configured, nothing is sent.
func TestSpawnSendsKeysToABusyPane(t *testing.T) {
	t.Parallel()
	withKeys := strings.Replace(teamConfig, "layout = \"tabs\"\n", "layout = \"tabs\"\n\n[projects.herdr-agentisan.spawn]\nshell_ready_keys = [\"enter\"]\nshell_ready_after_s = 0\n", 1)
	f := newFixture(t, withKeys)
	f.h.fgProgram = true

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, [][]string{{"enter"}}, f.h.keys[res.Workers[0].PaneID])

	stuck := newFixture(t, withKeys)
	stuck.h.fgProgram, stuck.h.stuckFg = true, true
	stuck.svc.BusyWindow = 200 * time.Millisecond
	_, err = stuck.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	require.Len(t, stuck.h.keys, 1)
	for _, sent := range stuck.h.keys {
		assert.Equal(t, [][]string{{"enter"}}, sent, "sent once, though the pane stayed busy")
	}

	g := newFixture(t, teamConfig)
	g.h.fgProgram = true
	g.svc.BusyWindow = 200 * time.Millisecond
	_, err = g.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Empty(t, g.h.keys, "no keys configured, none sent")
}

// TestSpawnCleansUpWhenATabFails: a tab that cannot open fails the spawn
// before any agent starts, and the workers opened before it have their panes
// closed and their rows failed. A tab that opens but cannot be labelled, or
// whose row cannot be recorded, is closed again too.
func TestSpawnCleansUpWhenATabFails(t *testing.T) {
	t.Parallel()
	t.Run("the second tab", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, teamConfig)
		f.h.fail["tab.create"] = "workspace_not_found"
		f.h.failAfter["tab.create"] = 1

		_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
		require.ErrorIs(t, err, workforce.ErrHerdr)
		assert.Len(t, f.h.params("tab.create"), 2)
		assert.Empty(t, f.h.params("agent.start"))
		assert.Nil(t, f.h.tabByLabel("ha-coder-1"), "the first worker's tab is closed again")
		assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-1").Status)
	})
	t.Run("a new workspace's tab that cannot be labelled", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, teamConfig+"\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n[projects.assay.groups.qa]\nworkers = 0\nslots = 1\n")
		f.h.fail["tab.rename"] = "server_unavailable"

		_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Selector: workforce.Selector{Project: "assay"}, Group: "qa", Count: 1})
		require.ErrorIs(t, err, workforce.ErrHerdr)
		assert.Len(t, f.h.params("workspace.create"), 1)
		assert.Len(t, f.h.params("pane.close"), 1, "its root pane is closed, and the workspace with it")
		f.h.mu.Lock()
		for _, w := range f.h.workspaces {
			assert.NotEqual(t, "assay", w.label)
		}
		f.h.mu.Unlock()
		_, err = f.st.WorkerRow(t.Context(), "as-qa-1")
		require.ErrorIs(t, err, store.ErrNoWorker, "no row was bound")
	})
	t.Run("a row that cannot be recorded", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, teamConfig)
		f.h.onCall = func(method string) {
			if method == "tab.create" {
				_ = f.st.Close()
			}
		}

		_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
		require.ErrorIs(t, err, store.ErrStore)
		assert.Len(t, f.h.params("pane.close"), 1)
		assert.Nil(t, f.h.tabByLabel("ha-coder-1"), "its tab is closed again")
		assert.Empty(t, f.h.params("agent.start"))
	})
}

// TestSpawnCleanupOfAGonePane: cleaning up a worker that did not come up, a
// pane herdr no longer has is closed already, no failure of its own, and a
// pane id herdr gave another terminal is left alone (A35); a close herdr
// refuses is reported beside the worker's failure.
func TestSpawnCleanupOfAGonePane(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		code      string
		reissued  bool
		wantHerdr bool
	}{
		"gone already":    {},
		"its id reissued": {reissued: true},
		"close refused":   {code: "server_unavailable", wantHerdr: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			f.h.startStatus = "blocked"
			switch {
			case tc.code != "":
				f.h.fail["pane.close"] = tc.code
			default:
				f.h.onCall = func(method string) { // under the fake's lock
					if method != "pane.get" {
						return
					}
					i := slices.IndexFunc(f.h.panes, func(p *fakePane) bool { return p.name == "ha-coder-1" })
					if i >= 0 && tc.reissued {
						f.h.panes[i].terminal, f.h.panes[i].name = "term_stranger", ""
					} else if i >= 0 {
						f.h.panes = slices.Delete(f.h.panes, i, i+1)
					}
				}
			}

			_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
			require.ErrorIs(t, err, workforce.ErrSpawnFailed)
			assert.Contains(t, err.Error(), "blocked during startup")
			assert.Equal(t, tc.wantHerdr, errors.Is(err, workforce.ErrHerdr))
			assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-1").Status)
			if tc.reissued {
				assert.Empty(t, f.h.params("pane.close"), "a stranger at the worker's old id is never closed")
			}
		})
	}
}

// TestSpawnLeavesAWorkerRetiredWhileStarting: a worker retired while its
// agent starts keeps its retired row when the start then fails, and the
// failure is the agent's, not a missing live row's.
func TestSpawnLeavesAWorkerRetiredWhileStarting(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.startStatus = "blocked"
	var retireErr error
	f.h.onCall = func(method string) {
		if method == "agent.start" {
			retireErr = f.st.SetWorkerStatus(context.Background(), store.Worker{LogicalID: "ha-coder-1"}, store.StatusRetired, time.Now())
		}
	}

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	f.h.mu.Lock()
	rerr := retireErr
	f.h.mu.Unlock()
	require.NoError(t, rerr)
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Contains(t, err.Error(), "blocked during startup")
	assert.NotErrorIs(t, err, store.ErrNoWorker)
	assert.Equal(t, store.StatusRetired, f.row(t, "ha-coder-1").Status)
}

// TestSpawnRunsCodexOffTheDaemon: every Codex launch gets --no-daemon (A22),
// once, since Codex refuses it twice; a Claude launch never does
// (TestSpawnOpensOneTabPerWorker). A qa's Codex also gets its type's
// sandbox, after it (A59, TestSpawnGivesCodexItsTypesSandbox).
func TestSpawnRunsCodexOffTheDaemon(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		agent string
		want  []any
	}{
		"a group's own codex":        {agent: `{ command = ["codex"] }`, want: []any{"--no-daemon", "--sandbox", "danger-full-access", "-c", "check_for_update_on_startup=false"}},
		"with its model":             {agent: `{ command = ["codex"], model = "o3" }`, want: []any{"--no-daemon", "--sandbox", "danger-full-access", "--model", "o3", "-c", "check_for_update_on_startup=false"}},
		"the flag already in it":     {agent: `{ command = ["codex", "-s", "workspace-write", "--no-daemon"] }`, want: []any{"-s", "workspace-write", "--no-daemon", "-c", "check_for_update_on_startup=false"}},
		"an earlier true":            {agent: `{ command = ["codex", "-c", "check_for_update_on_startup=true"] }`, want: []any{"-c", "check_for_update_on_startup=true", "--no-daemon", "--sandbox", "danger-full-access", "-c", "check_for_update_on_startup=false"}},
		"a command that is no codex": {agent: `{ command = ["claude"] }`, want: withHooksAny("--name", "ha-qa-1")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, strings.Replace(teamConfig, "[projects.herdr-agentisan.groups.qa]\n", "[projects.herdr-agentisan.groups.qa]\nagent = "+tc.agent+"\n", 1))

			_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "qa", Count: 1})
			require.NoError(t, err)
			assert.Equal(t, tc.want, f.h.params("agent.start")[0]["args"])
		})
	}
}

// TestSpawnACodexThatStopsAtStartup: a Codex blocked at startup, or at a
// startup prompt herdr does not report as blocked, before or after its
// composer, fails naming that prompt by its menu line; only a blocked one
// with no prompt, or one with no composer, gets the generic text. A Claude
// blocked is told as before, and a screen herdr cannot read fails the worker
// at any read (A65). Nothing is typed, its pane is closed, no screen quoted.
func TestSpawnACodexThatStopsAtStartup(t *testing.T) {
	t.Parallel()
	const step = "ask the user to start `codex --no-daemon` once in a herdr pane in the repo, choose \"Skip until next version\", trust the hooks and the folder"
	const update, hooks, trust = "› 1. Update now\n  3. Skip until next version", "Hooks need review", "Trust this folder?\n› 1. Trust and continue"
	after := func(screen string) func(*fakeHerdr) { // Codex's startup draft gave way to a prompt
		return func(h *fakeHerdr) {
			h.onCall = func(method string) {
				if method == "pane.wait_for_output" && h.calls[method] == 1 {
					h.screen = screen
				}
			}
		}
	}
	for name, tc := range map[string]struct {
		group string
		knobs func(*fakeHerdr)
		says  string
		herdr bool
		// waits is how many screen reads the spawn makes; 0 checks none.
		waits int
	}{
		"blocked at the update picker": {group: "review", knobs: func(h *fakeHerdr) { h.startStatus, h.screen = "blocked", update }, says: "Codex is at its update prompt", waits: 1},
		"blocked at the hook review":   {group: "review", knobs: func(h *fakeHerdr) { h.startStatus, h.screen = "blocked", hooks }, says: "Codex is at its hook review", waits: 1},
		"blocked at the folder prompt": {group: "review", knobs: func(h *fakeHerdr) {
			h.startStatus, h.screen = "blocked", "Do you trust the contents of this directory?"
		}, says: "Codex is at its directory-trust prompt", waits: 1},
		"blocked at an unknown screen":  {group: "review", knobs: func(h *fakeHerdr) { h.startStatus = "blocked" }, says: "Codex is blocked during startup and is not ready for prompts", waits: 1},
		"at the update picker":          {group: "review", knobs: func(h *fakeHerdr) { h.screen = update }, says: "Codex is at its update prompt", waits: 1},
		"at its review":                 {group: "review", knobs: func(h *fakeHerdr) { h.screen = "Trust all and continue" }, says: "Codex is at its hook review", waits: 1},
		"at the folder prompt":          {group: "review", knobs: func(h *fakeHerdr) { h.screen = trust }, says: "Codex is at its directory-trust prompt", waits: 1},
		"with no composer":              {group: "review", knobs: func(h *fakeHerdr) { h.screen = "Welcome to Codex" }, says: "Codex never showed its composer", waits: 1},
		"update picker after its draft": {group: "review", knobs: after(update), says: "Codex is at its update prompt", waits: 2},
		"review after its draft":        {group: "review", knobs: after(hooks), says: "Codex is at its hook review", waits: 2},
		"folder prompt after its draft": {group: "review", knobs: after(trust), says: "Codex is at its directory-trust prompt", waits: 2},
		"a Claude blocked":              {group: "coder", knobs: func(h *fakeHerdr) { h.startStatus = "blocked" }, says: "ha-coder-1 is blocked during startup and is not ready for prompts"},
		"an unreadable screen":          {group: "review", knobs: func(h *fakeHerdr) { h.fail["pane.wait_for_output"] = "server_unavailable" }, says: "herdr call failed: read ha-review-1's screen", herdr: true, waits: 1},
		"an unreadable blocked screen": {group: "review", knobs: func(h *fakeHerdr) {
			h.startStatus, h.fail["pane.wait_for_output"] = "blocked", "server_unavailable"
		}, says: "herdr call failed: read ha-review-1's screen", herdr: true, waits: 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			tc.knobs(f.h)

			_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: tc.group, Count: 1})
			named := strings.HasPrefix(tc.says, "Codex is at its ")
			prefix := "spawn failed"
			if named {
				require.ErrorIs(t, err, workforce.ErrSpawnPrompt)
				require.NotErrorIs(t, err, workforce.ErrSpawnFailed)
				prefix = "spawn stopped at startup"
			} else {
				require.ErrorIs(t, err, workforce.ErrSpawnFailed)
			}
			want := prefix + ": ha-" + tc.group + "-1: " + tc.says
			if strings.HasPrefix(tc.says, "Codex ") {
				want += "; " + step
			}
			if named {
				want += "; spawn again only after the user answers the prompt"
			}
			if tc.herdr {
				assert.Contains(t, err.Error(), want)
			} else {
				assert.Equal(t, want, err.Error())
			}
			assert.Equal(t, tc.herdr, errors.Is(err, workforce.ErrHerdr))
			assert.Equal(t, store.StatusFailed, f.row(t, "ha-"+tc.group+"-1").Status)
			assert.Empty(t, f.h.keys)
			assert.Equal(t, []string{f.boss}, f.h.paneIDs(), "its pane is closed")
			if tc.waits > 0 {
				assert.Len(t, f.h.params("pane.wait_for_output"), tc.waits)
			}
		})
	}
}

func TestSpawnPromptRequiresCompleteCleanup(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		setup         func(*testing.T, *fixture)
		up            int
		panes         int
		retired       bool
		cancelAtClose bool
		closeStore    bool
		screens       map[string]string
		failCloseFor  string
		cause         error
		refused       bool
	}{
		"both named and closed": {refused: true},
		// The closes run concurrently. Refuse by worker name so both orders are covered.
		"first worker close refused":  {panes: 1, failCloseFor: "ha-coder-1", cause: workforce.ErrHerdr},
		"second worker close refused": {panes: 1, failCloseFor: "ha-coder-2", cause: workforce.ErrHerdr},
		"close answer lost": {setup: func(t *testing.T, f *fixture) {
			wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
				reply := next()
				if r.Method == "pane.close" {
					return herdrtest.Reply{Raw: []byte("broken")}
				}
				return reply
			})
		}},
		"one pane reissued": {panes: 1, setup: func(_ *testing.T, f *fixture) {
			f.h.onCall = func(method string) {
				if method == "pane.get" {
					for _, p := range f.h.panes {
						if p.name == "ha-coder-1" {
							p.terminal, p.name = "term_stranger", ""
						}
					}
				}
			}
		}},
		"one pane moved": {panes: 2, cause: workforce.ErrPaneChanged, setup: func(_ *testing.T, f *fixture) {
			f.h.onCall = func(method string) {
				if method != "pane.get" {
					return
				}
				for _, p := range f.h.panes {
					if p.name == "ha-coder-1" {
						// Keep the terminal listed under a new ID and reissue its old ID.
						replacement := f.h.newPane(p.ws, p.tab)
						p.id, replacement.id = replacement.id, p.id
						f.h.onCall = nil
						return
					}
				}
			}
		}},
		"one row already retired": {retired: true, setup: func(t *testing.T, f *fixture) {
			f.h.onCall = func(method string) {
				if method == "agent.start" && f.h.calls[method] == 0 {
					assert.NoError(t, f.st.SetWorkerStatus(t.Context(), store.Worker{LogicalID: "ha-coder-1"}, store.StatusRetired, time.Now()))
				}
			}
		}},
		"cancel at close":   {cancelAtClose: true},
		"store write fails": {closeStore: true},
		"one up":            {up: 1, panes: 1, screens: map[string]string{"ha-coder-2": codexComposer}},
		"first unnamed":     {screens: map[string]string{"ha-coder-1": "Welcome to Codex"}},
		"last unnamed":      {screens: map[string]string{"ha-coder-2": "Welcome to Codex"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.h.screen, f.h.screenByWorker = "Trust this folder?", tc.screens
			f.h.failCloseFor = tc.failCloseFor
			switch {
			case tc.cancelAtClose:
				f.h.onCall = func(method string) {
					if method == "pane.close" {
						cancel()
					}
				}
			case tc.closeStore:
				f.h.onCall = func(method string) {
					if method == "pane.wait_for_output" && f.h.calls[method] == 0 {
						assert.NoError(t, f.st.Close())
					}
				}
			case tc.setup != nil:
				tc.setup(t, f)
			}
			res, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: "coder", Provider: "codex", Count: 2})
			require.ErrorContains(t, err, "directory-trust prompt")
			assert.Len(t, res.Workers, tc.up)
			panes := f.h.paneIDs()
			assert.Len(t, panes, 1+tc.panes)
			if tc.cause != nil {
				assert.ErrorIs(t, err, tc.cause)
			}
			if tc.failCloseFor != "" {
				assert.ElementsMatch(t, []string{f.boss, f.row(t, tc.failCloseFor).PaneID}, panes)
			}
			if tc.refused {
				assert.ErrorIs(t, err, workforce.ErrSpawnPrompt)
				assert.NotErrorIs(t, err, workforce.ErrSpawnFailed)
				assert.ErrorContains(t, err, "only after the user")
			} else {
				assert.ErrorIs(t, err, workforce.ErrSpawnFailed)
				assert.NotErrorIs(t, err, workforce.ErrSpawnPrompt)
				assert.NotContains(t, err.Error(), "spawn again")
			}
			if tc.closeStore {
				assert.ErrorIs(t, err, store.ErrStore)
				return
			}
			for _, id := range []string{"ha-coder-1", "ha-coder-2"} {
				status := store.StatusFailed
				if tc.retired && id == "ha-coder-1" {
					status = store.StatusRetired
				}
				if len(res.Workers) == 1 && id == res.Workers[0].ID {
					status = store.StatusActive
				}
				assert.Equal(t, status, f.row(t, id).Status)
			}
		})
	}
}

func TestSpawnPromptUnknownJevDelivery(t *testing.T) {
	t.Parallel()
	f, _, _ := jevFixture(t, jevOn, jev.Answer{}, jev.ErrCall)
	f.h.screen = "Hooks need review"
	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Provider: "codex", Count: 1, Task: jevTask()})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.ErrorContains(t, err, "delivery unknown")
	assert.ErrorContains(t, err, "hook review")
	assert.NotContains(t, err.Error(), "spawn again")
}

func TestUpOnlyNamedPrompts(t *testing.T) {
	t.Parallel()
	config := strings.ReplaceAll(teamConfig, "workers = 2", "workers = 0")
	config = strings.Replace(config, "groups.qa]\nworkers = 1", "groups.qa]\nworkers = 0", 1)
	config = strings.Replace(config, "groups.review]\nworkers = 0", "groups.review]\nworkers = 1", 1)
	f := upFixture(t, config)
	f.h.screen = "Hooks need review"
	res, err := f.svc.Up(t.Context(), workforce.UpRequest{})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Empty(t, res.Workers)
	assert.ErrorContains(t, err, "hook review")
}

// TestSpawnSkipsAvailableCodexUpdate: with a newer Codex on offer, whose
// picker a launch without the override would stop at, a managed Codex ends
// its arguments with the update check turned off, even after an earlier
// true, and comes up with nothing typed; a passive banner above a healthy
// composer is no prompt (A65).
func TestSpawnSkipsAvailableCodexUpdate(t *testing.T) {
	t.Parallel()
	for name, screen := range map[string]string{"no banner": "", "a passive banner": strings.Join([]string{"Update available! 0.177.0 -> 0.177.3", codexComposer}, "\n")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, strings.Replace(teamConfig, "groups.review]\n", "groups.review]\nagent = { command = [\"codex\", \"-c\", \"check_for_update_on_startup=true\"] }\n", 1))
			f.h.updateAvailable, f.h.screen = true, screen

			_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "review", Count: 1})
			require.NoError(t, err)
			assert.Equal(t, store.StatusActive, f.row(t, "ha-review-1").Status)
			assert.Len(t, f.h.params("pane.wait_for_output"), 2)
			assert.Empty(t, f.h.keys)
		})
	}
}

// TestSpawnSkipsBlockedReadOnReissuedPane: a blocked Codex's screen is read
// only once pane.get proves the pane still holds its terminal; a pane id
// herdr gave another terminal is neither read nor closed (A35, A65).
func TestSpawnSkipsBlockedReadOnReissuedPane(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.startStatus = "blocked"
	f.h.onCall = func(method string) { // under the fake's lock
		if i := slices.IndexFunc(f.h.panes, func(p *fakePane) bool { return p.name == "ha-review-1" }); method == "pane.get" && i >= 0 {
			f.h.panes[i].terminal, f.h.panes[i].name = "term_stranger", ""
		}
	}

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "review", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Contains(t, err.Error(), "is no longer ha-review-1's pane")
	assert.Empty(t, f.h.params("pane.wait_for_output"), "a stranger's screen is never read")
	assert.Empty(t, f.h.params("pane.close"), "a stranger at the worker's old id is never closed")
}

// TestSpawnReadsACodexComposer: once herdr says a Codex worker is ready,
// spawn reads its screen for Codex's composer, or a startup prompt, for at
// most 1.5 s, then for a prompt alone for 500 ms, since Codex's
// startup draft shows the same composer before the review (A65); a Claude
// worker's screen is never read.
func TestSpawnReadsACodexComposer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "review", Count: 1})
	require.NoError(t, err)
	require.Len(t, res.Workers, 1)
	assert.Equal(t, store.StatusActive, f.row(t, "ha-review-1").Status)
	reads := f.h.params("pane.wait_for_output")
	require.Len(t, reads, 2)
	for i, want := range []struct {
		pattern string
		ms      float64
	}{
		{"Ask Codex to do anything|" + codexPrompts, 1500},
		{codexPrompts, 500},
	} {
		assert.Equal(t, res.Workers[0].PaneID, reads[i]["pane_id"])
		assert.Equal(t, "visible", reads[i]["source"])
		assert.Equal(t, map[string]any{"type": "regex", "value": want.pattern}, reads[i]["match"])
		assert.InDelta(t, want.ms, reads[i]["timeout_ms"], 0)
	}
	m := f.h.methods()
	assert.Less(t, lastIndex(m, "agent.get"), firstIndex(m, "pane.wait_for_output"), "read once herdr says it is ready")

	claude := newFixture(t, teamConfig)
	_, err = claude.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	assert.Empty(t, claude.h.params("pane.wait_for_output"), "a Claude worker's screen is never read")

	// The read follows the launch's kind, not the type: two Codex coders,
	// started together, each have their own screen read twice.
	coders := newFixture(t, strings.Replace(teamConfig, "schema_version = 1\n", "schema_version = 1\n[agent]\ncommand = [\"codex\"]\n", 1))
	res, err = coders.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
	require.NoError(t, err)
	require.Len(t, res.Workers, 2)
	read := map[any]int{}
	for _, r := range coders.h.params("pane.wait_for_output") {
		read[r["pane_id"]]++
	}
	assert.Equal(t, map[any]int{res.Workers[0].PaneID: 2, res.Workers[1].PaneID: 2}, read)
}

// TestSpawnWarnsOfCodexHooks: a spawn with a Codex worker warns, and never
// refuses, when Codex's ctx hooks are not installed or cannot be checked; a
// spawn with none asks nothing.
func TestSpawnWarnsOfCodexHooks(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		group     string
		installed bool
		err       error
		want      string
	}{
		"not installed":   {group: "review", want: "Codex's ctx hooks are not installed"},
		"installed":       {group: "review", installed: true},
		"not checkable":   {group: "review", err: errors.New("hooks.json is not JSON"), want: "could not check Codex's ctx hooks: hooks.json is not JSON"},
		"no Codex worker": {group: "coder"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			asked := false
			f.svc.CodexHooks = func() (bool, error) { asked = true; return tc.installed, tc.err }

			res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: tc.group, Count: 1})
			require.NoError(t, err)
			require.Len(t, res.Workers, 1)
			if tc.want == "" {
				assert.Empty(t, res.Warnings)
			} else {
				require.Len(t, res.Warnings, 1)
				assert.Contains(t, res.Warnings[0], tc.want)
			}
			assert.Equal(t, tc.group == "review", asked)
		})
	}
}

// wrapHerdr points the service at a server in front of f's fake that answers
// through h; next is the fake's own answer.
func wrapHerdr(t *testing.T, f *fixture, h func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply) *herdrtest.Server {
	t.Helper()
	srv := herdrtest.Start(t, func(r herdrtest.Request) herdrtest.Reply {
		return h(r, func() herdrtest.Reply { return f.h.handle(r) })
	})
	f.svc.Herdr = herdr.Client{SocketPath: srv.Path}
	return srv
}

func countCalls(srv *herdrtest.Server, method string) int {
	n := 0
	for _, r := range srv.Requests() {
		if r.Method == method {
			n++
		}
	}
	return n
}

// TestSpawnPollsAFailedAgentGet: an agent.get herdr refuses, the name not yet
// registered, or one whose connection drops, is polled again, not failed
// (QA #78).
func TestSpawnPollsAFailedAgentGet(t *testing.T) {
	t.Parallel()
	for name, fail := range map[string]herdrtest.Reply{
		"agent_not_found":      {Error: &herdrtest.ErrorBody{Code: "agent_not_found", Message: "agent_not_found"}},
		"a dropped connection": {Silent: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			var mu sync.Mutex
			n := 0
			srv := wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
				if r.Method == "agent.get" {
					mu.Lock()
					n++
					k := n
					mu.Unlock()
					if k <= 3 {
						return fail
					}
				}
				return next()
			})
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			res, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: "coder", Count: 1})
			require.NoError(t, err)
			require.Len(t, res.Workers, 1)
			assert.Equal(t, store.StatusActive, f.row(t, "ha-coder-1").Status)
			assert.GreaterOrEqual(t, countCalls(srv, "agent.get"), 4)
		})
	}
}

// TestSpawnPollsAnAgentGetThatTimesOut: an agent.get the client's own call
// timeout ends is polled again, as an unreachable herdr is (QA #78, F1).
func TestSpawnPollsAnAgentGetThatTimesOut(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	var held atomic.Bool
	srv := wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		if r.Method == "agent.get" && held.CompareAndSwap(false, true) {
			time.Sleep(2 * time.Second)
		}
		return next()
	})
	f.svc.Herdr.Timeout = 500 * time.Millisecond

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, store.StatusActive, f.row(t, "ha-coder-1").Status)
	assert.GreaterOrEqual(t, countCalls(srv, "agent.get"), 2)
}

// TestSpawnStartTimeoutFollowsTheDeadline: agent.start's timeout is the time
// the op has left, at most 90 s and never below herdr's 3,001 ms (QA #78).
func TestSpawnStartTimeoutFollowsTheDeadline(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		budget   time.Duration
		min, max float64
	}{
		"less than herdr's floor left": {budget: 2900 * time.Millisecond, min: 3001, max: 3001},
		"less than 90 s left":          {budget: 60 * time.Second, min: 45000, max: 60000},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			ctx, cancel := context.WithTimeout(t.Context(), tc.budget)
			defer cancel()

			_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: "coder", Count: 1})
			require.NoError(t, err)
			starts := f.h.params("agent.start")
			require.Len(t, starts, 1)
			ms, _ := starts[0]["timeout_ms"].(float64)
			assert.GreaterOrEqual(t, ms, tc.min)
			assert.LessOrEqual(t, ms, tc.max)
		})
	}
}

// TestSpawnRetriesOnlyABusyPane: only a busy pane is retried;
// agent_name_taken fails the worker on the first answer (QA #78).
func TestSpawnRetriesOnlyABusyPane(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.fail["agent.start"] = "agent_name_taken"

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Contains(t, err.Error(), "agent_name_taken")
	assert.Len(t, f.h.params("agent.start"), 1, "a taken name is not retried")
}

// TestSpawnWaitsForACodexStillStarting: a Codex still launching reports
// unknown and not interactive_ready; it is waited for, not taken as ready
// (QA #78).
func TestSpawnWaitsForACodexStillStarting(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.readyAfter = 3

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "review", Count: 1})
	require.NoError(t, err)
	require.Len(t, res.Workers, 1)
	assert.GreaterOrEqual(t, len(f.h.params("agent.get")), 4, "polled until herdr settles it")
}

// TestSpawnWaitsOutAnIdlePendingLaunch: an agent idle but not yet interactive
// while its launch is pending is still starting, not exited (QA #78).
func TestSpawnWaitsOutAnIdlePendingLaunch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.readyAfter = 3
	f.h.onCall = func(method string) {
		if method != "agent.get" {
			return
		}
		for _, p := range f.h.panes {
			if p.name == "ha-coder-1" && p.pending {
				p.status = "idle"
			}
		}
	}

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
	assert.Equal(t, store.StatusActive, f.row(t, "ha-coder-1").Status)
}

// TestSpawnTakesDoneAndReadyAsUp: an agent herdr reports done and
// interactive_ready is up (QA #78).
func TestSpawnTakesDoneAndReadyAsUp(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		rep := next()
		if r.Method == "agent.get" {
			if m, ok := rep.Result.(map[string]any); ok {
				if a, ok := m["agent"].(map[string]any); ok && a["agent_status"] == "idle" {
					a["agent_status"] = "done"
				}
			}
		}
		return rep
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: "coder", Count: 1})
	require.NoError(t, err)
}

// TestSpawnKeysWaitForShellReadyAfter: the keys wait shell_ready_after_s; a
// pane freed before then never gets them, and one still busy at the window's
// end gets none either, as A23 says (QA #78).
func TestSpawnKeysWaitForShellReadyAfter(t *testing.T) {
	t.Parallel()
	cfg := strings.Replace(teamConfig, "layout = \"tabs\"\n", "layout = \"tabs\"\n\n[projects.herdr-agentisan.spawn]\nshell_ready_keys = [\"enter\"]\nshell_ready_after_s = 2\n", 1)
	f := newFixture(t, cfg)
	f.h.fgProgram = true
	f.svc.BusyWindow = 300 * time.Millisecond

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Empty(t, f.h.keys, "not due within the busy window")
}

// TestSpawnSendsNoKeysWithoutAShellPID: a pane whose shell pid herdr does not
// know gets no keys: spawn cannot tell whether the shell itself has the
// terminal (QA #78).
func TestSpawnSendsNoKeysWithoutAShellPID(t *testing.T) {
	t.Parallel()
	cfg := strings.Replace(teamConfig, "layout = \"tabs\"\n", "layout = \"tabs\"\n\n[projects.herdr-agentisan.spawn]\nshell_ready_keys = [\"enter\"]\nshell_ready_after_s = 0\n", 1)
	f := newFixture(t, cfg)
	f.h.fgProgram = true
	f.svc.BusyWindow = 300 * time.Millisecond
	wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		rep := next()
		if r.Method == "pane.process_info" {
			if m, ok := rep.Result.(map[string]any); ok {
				if pi, ok := m["process_info"].(map[string]any); ok {
					pi["shell_pid"] = 0
				}
			}
		}
		return rep
	})

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Empty(t, f.h.keys)
}

// TestSpawnSeesTheHookReviewByItsTrustLine: Codex's hook review is told by
// either of its lines (QA #78).
func TestSpawnSeesTheHookReviewByItsTrustLine(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.h.screen = "Trust all and continue"

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "review", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnPrompt)
	assert.Contains(t, err.Error(), "Codex is at its hook review")
	assert.Len(t, f.h.params("pane.wait_for_output"), 1, "the trust line refuses on the positive read")
}

// TestSpawnCancelsEitherCodexRead: cancellation ends either screen read and
// fails/closes the worker before herdr releases its held reply (QA #141 L2/C1).
// An ended operation keeps context.Canceled, with no startup-screen hint.
func TestSpawnCancelsEitherCodexRead(t *testing.T) {
	t.Parallel()
	for name, which := range map[string]int32{"composer": 1, "hook review": 2} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			release := make(chan struct{})
			var once sync.Once
			releaseReply := func() { once.Do(func() { close(release) }) }
			defer releaseReply()
			entered := make(chan struct{})
			var reads atomic.Int32
			srv := wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
				if r.Method == "pane.wait_for_output" && reads.Add(1) == which {
					close(entered)
					<-release
				}
				return next()
			})
			result := make(chan error, 1)
			go func() {
				_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Group: "review", Count: 1})
				result <- err
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("screen read was not entered")
			}
			cancel()
			select {
			case err := <-result:
				require.ErrorIs(t, err, workforce.ErrSpawnFailed)
				require.ErrorIs(t, err, context.Canceled)
				assert.NotErrorIs(t, err, workforce.ErrHerdr)
				assert.NotContains(t, err.Error(), "Codex is at its")
				assert.Equal(t, store.StatusFailed, f.row(t, "ha-review-1").Status)
				assert.Equal(t, 1, countCalls(srv, "pane.close"), "cleanup finishes before the held reply is released")
				assert.Equal(t, []string{f.boss}, f.h.paneIDs(), "only the boss remains before reply release")
			case <-time.After(time.Second):
				t.Error("spawn did not end on cancellation before the screen reply")
				releaseReply()
				select {
				case <-result:
				case <-time.After(5 * time.Second):
					t.Error("spawn did not settle after reply release")
				}
			}
		})
	}
}

// TestSpawnRefusesABadModelBeforeThePreflight: a --model A46 refuses never
// runs the preflight, as A23 says (QA #78).
func TestSpawnRefusesABadModelBeforeThePreflight(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	called := false
	f.svc.Preflight = func(context.Context, string) error { called = true; return nil }

	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1, Model: "-x"})
	require.ErrorIs(t, err, workforce.ErrBadRequest)
	assert.False(t, called)
}

// TestSpawnKeepsAnotherProjectsIDs: an id is one row across every project, so
// another project's, retired or lost, is never rebound into this one: its
// queue and handoffs stay that project's, and spawn takes the next free n
// (QA #78 F4).
func TestSpawnKeepsAnotherProjectsIDs(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	f.bindRow(t, "ha-coder-1", "coder", "w99:p1")
	f.exec(t, "UPDATE workers SET project = 'old-ha', terminal_id = 'term_old1', status = 'retired', retired_at = 1 WHERE logical_id = 'ha-coder-1'")
	f.bindRow(t, "ha-coder-2", "coder", "w99:p2")
	f.exec(t, "UPDATE workers SET project = 'old-ha', terminal_id = 'term_old2', status = 'lost' WHERE logical_id = 'ha-coder-2'")

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
	require.NoError(t, err)
	require.Len(t, res.Workers, 2)
	assert.Equal(t, []string{"ha-coder-3", "ha-coder-4"}, []string{res.Workers[0].ID, res.Workers[1].ID})
	for _, id := range []string{"ha-coder-1", "ha-coder-2"} {
		row := f.row(t, id)
		assert.Equal(t, "old-ha", row.Project, id)
		assert.Zero(t, row.Generation, id)
	}
	assert.Equal(t, store.StatusLost, f.row(t, "ha-coder-2").Status)
}

// TestSpawnCleansUpAtOnce: the workers up are marked active first, then every
// worker that did not come up is cleaned up at once, on one budget, so a
// slow herdr holds the reply for one cleanup, not one after another (QA #78
// N1).
func TestSpawnCleansUpAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	var (
		mu       sync.Mutex
		arrived  int
		together int
	)
	all := make(chan struct{})
	wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		switch {
		case r.Method == "agent.start" && !strings.Contains(string(r.Params), `"ha-coder-1"`):
			return errReply("invalid_agent_name")
		case r.Method == "pane.close":
			mu.Lock()
			if arrived++; arrived == 2 {
				close(all)
			}
			mu.Unlock()
			select {
			case <-all:
				mu.Lock()
				together++
				mu.Unlock()
			case <-time.After(2 * time.Second):
			}
		}
		return next()
	})

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 3})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	mu.Lock()
	assert.Equal(t, 2, together, "both cleanups were in flight at once")
	mu.Unlock()
	require.Len(t, res.Workers, 1)
	assert.Equal(t, store.StatusActive, f.row(t, "ha-coder-1").Status)
	for _, id := range []string{"ha-coder-2", "ha-coder-3"} {
		assert.Equal(t, store.StatusFailed, f.row(t, id).Status)
		assert.Nil(t, f.h.tabByLabel(id))
	}
}

// TestSpawnMarksTheWorkersUpActiveFirst: one worker comes up while its
// sibling fails, and herdr holds the sibling's cleanup past the whole settle
// budget. The worker up was marked active before any cleanup ran, so it
// stays active, and the sibling's row ends failed (QA #78 N1, QA #96 P3).
func TestSpawnMarksTheWorkersUpActiveFirst(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	release := make(chan struct{})
	wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		switch {
		case r.Method == "agent.start" && strings.Contains(string(r.Params), `"ha-coder-2"`):
			return errReply("invalid_agent_name")
		case r.Method == "pane.get":
			<-release // the cleanup's pane.get, past the settle budget
		}
		return next()
	})
	// After wrapHerdr's own: cleanups run last first, so the held pane.get is
	// released before the server closes.
	t.Cleanup(func() { close(release) })

	res, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 2})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	require.Len(t, res.Workers, 1)
	assert.Equal(t, "ha-coder-1", res.Workers[0].ID)
	assert.Equal(t, store.StatusActive, f.row(t, "ha-coder-1").Status)
	assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-2").Status)
}

// TestSpawnClosesWhatItOpenedWhenCancelled: a spawn whose own context ends,
// at a shutdown's cancel or its deadline, while it opens a worker still
// closes the tab or workspace it just opened, on a settle context of its own:
// on the op's, the close would fail at once and leave a pane no row binds,
// whose label takes the id. Both of open's cleanups: the new workspace's tab
// label refused, and the row's write on the ended context, for a first worker
// and for a later one, whose pane is closed with the worker opened before it
// (NERD-5350).
func TestSpawnClosesWhatItOpenedWhenCancelled(t *testing.T) {
	t.Parallel()
	const assay = "\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n[projects.assay.groups.qa]\nworkers = 1\nslots = 2\n"
	tests := map[string]struct {
		req workforce.SpawnRequest
		id  string
		// opens is the call that opened the worker's pane; opens2, that it
		// opened two, the first worker's and the failed one's.
		opens  string
		opens2 bool
		// cut ends the op's context where the test wants it to fail.
		cut func(f *fixture, cancel context.CancelFunc) *herdrtest.Server
	}{
		"the new workspace's tab label": {
			req: workforce.SpawnRequest{Selector: workforce.Selector{Project: "assay"}, Group: "qa", Count: 1}, id: "as-qa-1", opens: "workspace.create",
			cut: func(f *fixture, cancel context.CancelFunc) *herdrtest.Server {
				return wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
					if r.Method == "tab.rename" {
						cancel()
						return errReply("server_error")
					}
					return next()
				})
			},
		},
		"the row, after the tab opened": {
			req: workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "coder", Count: 1}, id: "ha-coder-1", opens: "tab.create",
			cut: func(f *fixture, cancel context.CancelFunc) *herdrtest.Server { return cutAtRow(t, f, cancel, 1) },
		},
		"a later worker's row": {
			req: workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "coder", Count: 2}, id: "ha-coder-2", opens: "tab.create", opens2: true,
			cut: func(f *fixture, cancel context.CancelFunc) *herdrtest.Server { return cutAtRow(t, f, cancel, 2) },
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, teamConfig+assay)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			srv := tc.cut(f, cancel)

			_, err := f.svc.Spawn(ctx, tc.req)
			require.Error(t, err)
			opened := 1
			if tc.opens2 {
				opened = 2
			}
			require.Equal(t, opened, countCalls(srv, tc.opens), "the worker's pane was opened, then its open failed: %v", err)
			assert.Nil(t, f.h.tabByLabel(tc.id), "no tab of %s is left open", tc.id)
			assert.False(t, f.h.hasWorkspace("assay"), "nor a workspace opened for it")
			assert.Equal(t, []string{f.boss}, f.h.paneIDs(), "only the boss's pane is left")
			_, err = f.st.WorkerRow(t.Context(), tc.id)
			assert.ErrorIs(t, err, store.ErrNoWorker, "and no row binds anything")
		})
	}
}

// cutAtRow ends the op's context right before the nth tab.create's worker's
// row is written, after that tab is open: the row's stamp is read just then.
func cutAtRow(t *testing.T, f *fixture, cancel context.CancelFunc, n int32) *herdrtest.Server {
	t.Helper()
	var tabs atomic.Int32
	srv := wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		reply := next()
		if r.Method == "tab.create" {
			tabs.Add(1)
		}
		return reply
	})
	f.svc.Now = func() time.Time {
		if tabs.Load() == n {
			cancel()
		}
		return time.Now()
	}
	return srv
}

// TestSpawnCleansUpAFailedOpenOnOneBudget: when a later worker's open fails,
// the pane it opened and the workers opened before it are cleaned up at once
// on one settle budget, so a herdr that holds every close past it keeps the
// workforce lock, and a daemon's stop, waiting that budget once, not once per
// cleanup (#96's review of NERD-5350). The worker opened before is failed,
// and the failed open's pane binds no row.
func TestSpawnCleansUpAFailedOpenOnOneBudget(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	release := make(chan struct{})
	var tabs atomic.Int32
	wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		if r.Method == "pane.get" {
			<-release // every cleanup's pane.get, past the settle budget
		}
		reply := next()
		if r.Method == "tab.create" {
			tabs.Add(1)
		}
		return reply
	})
	// After wrapHerdr's own: cleanups run last first, so the held calls are
	// released before the server closes.
	t.Cleanup(func() { close(release) })
	var cut time.Time
	// The second worker's row is stamped right before its write, after its
	// tab opened: the op's context ends there.
	f.svc.Now = func() time.Time {
		if tabs.Load() == 2 && cut.IsZero() {
			cut = time.Now()
			cancel()
		}
		return time.Now()
	}

	_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "coder", Count: 2})
	require.Error(t, err)
	require.False(t, cut.IsZero(), "the second open failed on the cut: %v", err)
	assert.Less(t, time.Since(cut), 6*time.Second, "one 4 s settle budget for every cleanup, not one each")
	assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-1").Status)
	_, err = f.st.WorkerRow(t.Context(), "ha-coder-2")
	assert.ErrorIs(t, err, store.ErrNoWorker)
}

// TestSpawnsEndOnTheirCancel: a shutdown cancels the daemon's in-flight ops
// (ADR-001 A23, NERD-5350 item 2). A spawn held inside the workforce lock on a
// herdr call, and one queued behind that lock, both end at the cancel: the
// herdr call is cut off at once, the first one's cleanup runs on its own
// settle budget, and the queued one fails its first call. So a daemon's stop
// waits about the settle budget, never a spawn's budget.
func TestSpawnsEndOnTheirCancel(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig+"\n[projects.assay]\nrepo = \"REPO\"\nshort = \"as\"\n[projects.assay.groups.qa]\nworkers = 1\nslots = 2\n")
	held, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	srv := wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		if r.Method == "tab.rename" {
			once.Do(func() { close(held) })
			<-release // held past the cancel: only the client's cut-off ends the call
		}
		return next()
	})
	// After wrapHerdr's own: cleanups run last first, so the held call is
	// released before the server closes.
	t.Cleanup(func() { close(release) })
	checked := make(chan struct{}, 2)
	f.svc.Preflight = func(context.Context, string) error {
		checked <- struct{}{}
		return nil
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	first, queued := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Selector: workforce.Selector{Project: "assay"}, Group: "qa", Count: 1})
		first <- err
	}()
	wait := func(what string, ch <-chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case err := <-first:
			t.Fatalf("the first spawn ended before %s: %v", what, err)
		case <-time.After(10 * time.Second):
			t.Fatalf("the first spawn never reached %s", what)
		}
	}
	wait("its preflight", checked)
	wait("its tab.rename, inside the lock", held) // it holds the lock now
	go func() {
		_, err := f.svc.Spawn(ctx, workforce.SpawnRequest{Selector: workforce.Selector{Project: "herdr-agentisan"}, Group: "coder", Count: 1})
		queued <- err
	}()
	select {
	case <-checked:
	case err := <-queued:
		t.Fatalf("the second spawn ended before its preflight: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("the second spawn never reached its preflight")
	}
	// Past its preflight, a spawn's next herdr read is inside the lock.
	lists := countCalls(srv, "pane.list")
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, lists, countCalls(srv, "pane.list"), "the second spawn waits on the lock: it has read nothing since its preflight")

	cancel()
	cancelled := time.Now()
	for name, ch := range map[string]chan error{"the spawn holding the lock": first, "the spawn queued on it": queued} {
		select {
		case err := <-ch:
			require.Error(t, err, name)
		case <-time.After(10 * time.Second):
			t.Fatalf("%s outlived the cancel", name)
		}
	}
	assert.Less(t, time.Since(cancelled), 3*time.Second, "within the settle budget, not a spawn's")
	assert.False(t, f.h.hasWorkspace("assay"), "the first spawn's workspace is closed")
	assert.Equal(t, []string{f.boss}, f.h.paneIDs(), "and the queued spawn opened nothing")
}

// TestSpawnFailsTheRowBeforeASlowClose: a herdr that holds the cleanup's
// pane.get past the whole settle budget still leaves the row failed, never
// starting, where it would hold its slot for good, and the op still answers
// within the 5 s the daemon's exchange leaves it (QA #78 N1).
func TestSpawnFailsTheRowBeforeASlowClose(t *testing.T) {
	t.Parallel()
	f := newFixture(t, teamConfig)
	release := make(chan struct{})
	wrapHerdr(t, f, func(r herdrtest.Request, next func() herdrtest.Reply) herdrtest.Reply {
		switch r.Method {
		case "agent.start":
			return errReply("invalid_agent_name")
		case "pane.get":
			<-release // herdr answering later than the whole budget
		}
		return next()
	})
	t.Cleanup(func() { close(release) })

	began := time.Now()
	_, err := f.svc.Spawn(t.Context(), workforce.SpawnRequest{Group: "coder", Count: 1})
	require.ErrorIs(t, err, workforce.ErrSpawnFailed)
	assert.Less(t, time.Since(began), 5*time.Second, "answered within the exchange")
	assert.Equal(t, store.StatusFailed, f.row(t, "ha-coder-1").Status)
}
