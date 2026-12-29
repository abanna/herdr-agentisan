package workforce

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// StatusRequest is team status.
type StatusRequest struct {
	Selector
	Prove MessageCaller `json:"-"`
}

// Member is one pane of a team: a worker, or one of the boss's panes.
type Member struct {
	// ID is the worker's logical id: its row's, else its tab's label when
	// Retire takes this pane by it (retireLabel), else its pane id.
	ID string `json:"id"`
	// Recorded is true when a live workers row binds the pane.
	Recorded bool   `json:"recorded"`
	PaneID   string `json:"pane_id"`
	// Generation is the binding's generation, including zero, absent when unrecorded.
	Generation *int64 `json:"generation,omitempty"`
	// Agent is the agent herdr detects, such as "claude"; "" for a shell.
	Agent string `json:"agent"`
	// Provider is the agent its row records it was launched as, claude or
	// codex (ADR-001 A66); absent for a pane no row binds and for a row
	// bound before migration 0008 that routing did not launch (0008 copied
	// the routed provider into every row routing launched). Beside Agent,
	// it shows a pane that now runs another agent than its worker was
	// launched as.
	Provider string `json:"provider,omitempty"`
	Status   string `json:"status"`
	// Ctx is the context used, from the ctx token; null when absent, not a
	// percentage or on a pane herdr detects no agent in (ADR-001 A27), never
	// 0 for unknown.
	Ctx   *int   `json:"ctx"`
	Item  string `json:"item"`
	Stage string `json:"stage"`
	// IdleS is how long the pane has been idle or done, in seconds, as
	// far as this daemon has seen; null when it is not at rest, or when
	// the poll does not time its team: the poll reads the teams once, at
	// start (A19), so one added since has none until the daemon restarts.
	IdleS *int64 `json:"idle_s"`
	// StageStale is set when the stage no longer says what the worker is
	// doing (ADR-001 A42): nothing reported it again in the pane's latest
	// turn, as far as this daemon has seen, or herdr detects no agent in it.
	StageStale bool `json:"stage_stale"`
	// StageAt is when the stage was last reported, from the pane's stage_at
	// token; null when absent, unreadable or ahead of the daemon's clock.
	StageAt *time.Time `json:"stage_at"`
}

// GroupStatus is one group of a team.
type GroupStatus struct {
	Name            string `json:"name"`
	Purpose         string `json:"purpose,omitempty"`
	DefaultProvider string `json:"default_provider,omitempty"`
	// Workers and Slots are the group's configured default and cap; 0 for
	// a type found in herdr but not configured.
	Workers int `json:"workers"`
	Slots   int `json:"slots"`
	// Occupied counts the panes taking a slot (see occupied); Open is
	// Slots-Occupied, never below 0.
	Occupied   int      `json:"occupied"`
	Open       int      `json:"open"`
	Configured bool     `json:"configured"`
	Targets    []string `json:"targets"`
	Members    []Member `json:"members"`
}

// UnboundWorker is a live workers row of the team that binds no pane
// (ADR-001 A35).
type UnboundWorker struct {
	ID    string `json:"id"`
	Group string `json:"group"`
	// PaneID is the pane the row was last seen on: a hint, never a pane to
	// act on.
	PaneID string `json:"pane_id"`
	// Status is the row's: lost once the team poll found no pane holding
	// it, else what it was while herdr lists its terminal nowhere, until
	// the poll re-keys or loses it.
	Status string `json:"status"`
	// Provider is the agent the row records it was launched as (A66);
	// absent for a row bound before migration 0008 that routing did not
	// launch (0008 copied the routed provider into every row routing
	// launched).
	Provider string `json:"provider,omitempty"`
	// Generation identifies the binding even when its pane is gone.
	Generation int64 `json:"generation"`
}

// StatusResult is team status's answer.
type StatusResult struct {
	Project string `json:"project"`
	Layout  string `json:"layout"`
	// ProviderAdvice is a suggestion for the boss. It never selects a provider.
	ProviderAdvice string `json:"provider_advice"`
	// Workspaces are the team's workspaces in herdr.
	Workspaces []string      `json:"workspaces"`
	Groups     []GroupStatus `json:"groups"`
	Boss       []Member      `json:"boss"`
	// Unbound are the team's live rows no pane is bound to, by id.
	Unbound []UnboundWorker `json:"unbound"`
	// WaitingMail includes pending handoffs and is independent of configuration warnings.
	WaitingMail []store.WaitingMail `json:"waiting_mail,omitempty"`
	// Warnings describe name mismatches, held boss mail or refused board access.
	Warnings []string `json:"warnings,omitempty"`
}

// Status reports a team: every group, configured or found, with its counts
// and members, and the boss's panes.
func (s *Service) Status(ctx context.Context, req StatusRequest) (StatusResult, error) {
	teams, err := s.teams()
	if err != nil {
		return StatusResult{}, err
	}
	l, err := s.readLayout(ctx)
	if err != nil {
		return StatusResult{}, err
	}
	t, err := selectTeam(req.Selector, teams, l)
	rs := make(team.Resolvers, len(teams))
	for i, cfg := range teams {
		rs[i] = tabsOf(cfg)
	}
	var missing string
	if lost := rs.MissingLabels(l.Layout); len(lost) != 0 && req.Prove != nil {
		if pane, proofErr := req.Prove(l.Panes); proofErr == nil && pane != "" {
			p, _ := l.pane(pane)
			missing = lost[p.TabID]
		}
	}
	if errors.Is(err, ErrBadRequest) && missing != "" {
		return StatusResult{}, fmt.Errorf("%w. %s", err, MissingLabel(missing))
	}
	if err != nil {
		return StatusResult{}, err
	}
	p, err := s.profile(t.Project)
	if err != nil {
		return StatusResult{}, err
	}
	rows, err := s.Store.Workers(ctx)
	if err != nil {
		return StatusResult{}, fmt.Errorf("read workers: %w", err)
	}
	m := team.Build(l.Layout, recorded{l.resolver(t), rows}, rows)
	var pr team.Project
	if i := slices.IndexFunc(m.Projects, func(p team.Project) bool { return p.Name == t.Project }); i >= 0 {
		pr = m.Projects[i]
	}
	out := StatusResult{Project: t.Project, Layout: t.Layout, Workspaces: slices.Clone(pr.Workspaces), Groups: []GroupStatus{}, Boss: []Member{}, Unbound: unbound(t.Project, l, rows), Warnings: s.bossUnnamed(ctx, t, pr)}
	out.Warnings = append(out.Warnings, l.workerNameWarnings(rows, t.Project, nil)...)
	if missing == t.Project {
		out.Warnings = append(out.Warnings, MissingLabel(missing))
	}
	if out.Workspaces == nil {
		out.Workspaces = []string{}
	}
	for _, w := range pr.Boss {
		out.Boss = append(out.Boss, s.member(w, nil))
	}
	found := map[string]team.Group{}
	for _, g := range pr.Groups {
		found[g.Name] = g
	}
	all := configured(p)
	for name := range found {
		if !slices.Contains(all, name) {
			all = append(all, name)
		}
	}
	// Follow the team model's group order, or sort by name before the
	// team's workspace exists.
	for _, name := range groupOrder(all, pr.Order) {
		cfg, ok := p.Groups[name]
		g := GroupStatus{Name: name, Workers: cfg.Workers, Slots: cfg.Slots, Configured: ok && !cfg.DescribesOnly, Occupied: occupied(pr, name), Targets: []string{}, Members: []Member{}}
		g.Purpose = cmp.Or(cfg.Description, groupPurpose[name])
		if g.Configured {
			g.DefaultProvider = p.DefaultProvider(name)
		}
		g.Open = max(g.Slots-g.Occupied, 0)
		for _, tg := range found[name].Targets {
			g.Targets = append(g.Targets, tg.WorkspaceID)
		}
		for _, w := range found[name].Workers {
			mem := s.member(w, rows)
			if !w.Bound {
				mem.ID = cmp.Or(s.retireLabel(ctx, w.Pane, teams, l, rows), mem.ID)
			}
			g.Members = append(g.Members, mem)
		}
		out.Groups = append(out.Groups, g)
	}
	out.WaitingMail, err = s.Store.WaitingMail(ctx, t.Project, s.now())
	if err != nil {
		return StatusResult{}, fmt.Errorf("read waiting mail: %w", err)
	}
	out.ProviderAdvice = s.providerAdvice(out.Groups)
	return out, nil
}

// unbound are project's rows that bind no pane in l: lost, or with a
// terminal herdr lists nowhere, rows being in logical id order.
func unbound(project string, l layout, rows []store.Worker) []UnboundWorker {
	listed := map[string]bool{}
	for _, p := range l.Panes {
		listed[p.TerminalID] = p.TerminalID != ""
	}
	out := []UnboundWorker{}
	for _, r := range rows {
		if r.Project == project && (r.Status == store.StatusLost || !listed[r.TerminalID]) {
			out = append(out, UnboundWorker{ID: r.LogicalID, Group: r.Group, PaneID: r.PaneID, Status: r.Status, Provider: r.Provider, Generation: r.Generation})
		}
	}
	return out
}

// retireLabel is the tab label Retire takes pane p by, "" when it takes
// another pane, or none, by it: a row has the id, ended or not, or a recorded
// worker is in the tab (#254). A row it cannot read is "" too, since a pane id
// always names its pane.
func (s *Service) retireLabel(ctx context.Context, p team.Pane, teams []settings.Team, l layout, rows []store.Worker) string {
	label := l.tabLabel(p.TabID)
	pane, ok := workerPane(label, teams, l)
	if _, held := boundInTab(p.TabID, l, team.Bindings(rows)); !ok || held || pane.PaneID != p.ID {
		return ""
	}
	if _, err := s.Store.WorkerRow(ctx, label); !errors.Is(err, store.ErrNoWorker) {
		return ""
	}
	return label
}

// member reports one worker of the model, with the provider its row among
// rows records.
func (s *Service) member(w team.Worker, rows []store.Worker) Member {
	start := s.Starts.Start(w.Pane.ID, w.Pane.TerminalID)
	w.Pane.GateWork(start)
	m := Member{
		ID: w.ID, Recorded: w.Bound, PaneID: w.Pane.ID, Agent: w.Pane.Agent, Status: string(w.Pane.Status),
		Item: w.Pane.Item, Stage: w.Pane.Stage,
	}
	if i := slices.IndexFunc(rows, func(r store.Worker) bool { return w.Bound && r.LogicalID == w.ID }); i >= 0 {
		m.Provider = rows[i].Provider
		m.Generation = new(rows[i].Generation)
	}
	// The poll's last starts gate it as they gate the snapshot's (A61).
	if n, ok := team.ParseCtx(team.CurrentCtx(w.Pane, start)); ok {
		m.Ctx = &n
	}
	if since, ok := s.Idle.Since(w.Pane.ID); ok {
		idle := max(int64(s.now().Sub(since).Seconds()), 0)
		m.IdleS = &idle
	}
	st := team.StageOf(w.Pane, s.Idle, s.now())
	m.StageStale = st.Stale
	if !st.At.IsZero() {
		at := st.At.UTC()
		m.StageAt = &at
	}
	return m
}

// occupied is how many of a type's slots are taken in a team: every pane of
// the type's group running an agent, recorded or not (a worker started by
// hand counts), and every pane a live row binds there, whose agent may still
// be starting.
func occupied(pr team.Project, typ string) int {
	n := 0
	for _, g := range pr.Groups {
		if g.Name != typ {
			continue
		}
		for _, w := range g.Workers {
			if w.Bound || w.Pane.IsAgent() {
				n++
			}
		}
	}
	return n
}

// WorkerCtxResult keeps unknown counts and ages distinct from zero.
type WorkerCtxResult struct {
	Ctx     *int   `json:"ctx"`
	AgeS    *int64 `json:"age_s"`
	Soft    int    `json:"soft"`
	Hard    int    `json:"hard"`
	Ceiling int    `json:"ceiling"`
}

// WorkerCtx reads the confirmed worker pane, never an inherited worker ID.
func (s *Service) WorkerCtx(ctx context.Context, caller string) (WorkerCtxResult, error) {
	var res WorkerCtxResult
	if caller == "" {
		return res, fmt.Errorf("%w: no caller pane confirmed", ErrBadRequest)
	}
	teams, err := s.teams()
	if err != nil {
		return res, err
	}
	l, err := s.readLayout(ctx)
	if err != nil {
		return res, err
	}
	pane, ok := l.pane(caller)
	if !ok {
		return res, fmt.Errorf("%w: caller pane %s is gone", ErrPaneChanged, caller)
	}
	rows, err := s.Store.Workers(ctx)
	if err != nil {
		return res, fmt.Errorf("read workers: %w", err)
	}
	place, worker, err := member(pane, teamsIn(teams, l, rows), "read your own ctx in team status under data.boss[].ctx")
	if err != nil {
		return res, err
	}
	if err := s.provePane(ctx, pane); err != nil {
		return res, err
	}
	res.Ctx = s.member(worker, rows).Ctx
	var window int64
	if res.Ctx != nil {
		window = worker.Pane.CtxWindow
	}
	ts := s.Rotations.For(place.Project).ForWindow(place.Group, worker.Pane.Agent, window)
	if len(ts) != 3 {
		return res, fmt.Errorf("%w: missing rotation thresholds", ErrConfig)
	}
	res.Soft, res.Hard, res.Ceiling = ts[0], ts[1], ts[2]
	at := worker.Pane.CtxAt
	if age := s.now().Sub(at); res.Ctx != nil && !at.IsZero() && age >= 0 {
		seconds := int64(age / time.Second)
		res.AgeS = &seconds
	}
	return res, nil
}
