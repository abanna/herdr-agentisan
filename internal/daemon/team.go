package daemon

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
	"github.com/abanna/herdr-agentisan/internal/telemetry"
	"github.com/abanna/herdr-agentisan/internal/testslots"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

// TeamOptions turn on the team poll (D3, D4, D5): on start and every poll
// after, the daemon rebuilds the team model from herdr and state.db, pushes
// `$team` to each team workspace and the ctx display to every
// agent pane (A28), and caches every team's snapshot, which the snapshot op
// serves (A18, A24). `daemon run` always sets them.
type TeamOptions struct {
	// ConfigDir holds herdr-agentisan.toml (HERDR_PLUGIN_CONFIG_DIR). The
	// poll reads every project's team from it once, when it starts (A19): a
	// team added later is found after a daemon restart. The workforce ops
	// read it afresh each time (A23), and group descriptions alone are
	// read again whenever the file changes (A36).
	ConfigDir string
	// Events receive each status change between two polls (D10, A21); nil
	// emits none. `daemon run` builds them with SetupEvents.
	Events *telemetry.Events
	// GitHub is the header's GitHub collection (A29), for every project
	// the same file gives a github repo.
	GitHub GitHubOptions
	// PluginRoot and Binary are the plugin's checkout and binary, which a
	// debugger worker's launch names (A32); `daemon run` sets them. Without
	// both, a debugger spawn is refused.
	PluginRoot, Binary string
	// Dashboard is the plugin pane team up opens as a team's dashboard
	// (A18, A23): internal/plugin's, which this package cannot import.
	Dashboard workforce.DashboardPane
	// CodexHooks reports whether Codex's ctx hooks are installed, read from
	// the daemon's own environment, for the warning a Codex spawn gives
	// without them (A22, A43); nil checks nothing.
	CodexHooks func() (bool, error)
	// CodexTurnHooks is CodexHooks for Codex's turn hooks, for a Codex
	// spawn's warning that its workers report no item or stage (A42).
	CodexTurnHooks func() (bool, error)
	// procLocks and proc, when set, stand in for /proc/locks and /proc in
	// counting the test slots, and readLocks for the reading of them
	// (tests).
	procLocks, proc string
	readLocks       func(procLocks, proc string) (*testslots.Reading, error)
}

// teamConfigOf maps each configured team to its workspace and tabs.
func teamConfigOf(teams []settings.Team, title string) team.Resolvers {
	r := make(team.Resolvers, 0, len(teams))
	for _, t := range teams {
		r = append(r, team.Tabs{Project: t.Project, Short: t.Short, Color: t.Color, DashboardTitle: title})
	}
	return r
}

// teamPoll is what one team poll works with besides herdr and state.db. Only
// the poll's goroutine touches it.
type teamPoll struct {
	weekly map[string]snapshot.Week

	cfg team.Resolvers
	// warned holds each tabs team's ignored workspaces as last logged.
	warned map[string]string
	// stages times each pane's stage across polls (A18).
	stages *team.StageClock
	// idle times each pane's rest across polls, for team status (A23).
	idle *team.IdleClock
	// starts holds each team agent pane's start, for team status (A61).
	starts *team.StartClock
	cache  *snapshotCache
	// header is each project's GitHub state, which the collector keeps
	// (A29).
	header *headerCache
	// models are each agent pane's launch model (A39).
	models *launchModels
	// descriptions are each project's group descriptions, re-read when the
	// shared file changes (A36).
	descriptions *groupDescriptions
	// slots counts each project's test slots (A31, A40).
	slots *slotCounter
	// bind keeps the workers rows bound to their panes (A35).
	bind *binder
	// notices tells each team's boss what the poll sees (A44).
	notices *notices
	names   *workforce.NameWatch
}

// startTeam starts the team poll when o.Team is set, and beside it the
// header's GitHub collection, the agent view's sync (A28 addendum) and the
// message dispatcher (A30); the poll caches each snapshot in cache, times
// each pane's rest in idle, gives views and the dispatcher each model,
// queues its notices for each boss, less those mutes silences (A44), and
// sets ready once it has reconciled the workers rows (A35). The function it
// returns stops all four and waits for them, so once it returns nothing more
// is pushed or typed, the view is cleared unless the server is gone, and no
// gh is left running.
func (o Options) startTeam(ctx context.Context, st *store.Store, ident Identity, cache *snapshotCache, idle *team.IdleClock, starts *team.StartClock, views *viewSync, ready *atomic.Bool, in *inbox, mutes *notice.Mutes, svc *workforce.Service) (stop func()) {
	if o.Team == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	header := newHeaderCache(o.Team.GitHub)
	n := o.newNotices(st, in, mutes)
	n.warnedUsage = make(map[usageWindow]bool)
	svc.Rotations = n.rotations // Published to workforce ops by the first reconcile's ready.Store(true).
	var wg sync.WaitGroup
	wg.Go(func() { o.collectGitHub(ctx, header, o.newGitHubNotices(st, n)) })
	wg.Go(func() { o.pollTeam(ctx, st, ident, cache, header, idle, starts, views, ready, in, n) })
	wg.Go(func() { o.syncView(ctx, views, ident) })
	wg.Go(func() { o.newDispatcher(st, in).run(ctx) })
	return func() {
		cancel()
		wg.Wait()
	}
}

// pollTeam pushes `$team` and the ctx displays now and every poll until ctx
// ends or the daemon's herdr server goes. Nothing clears the tokens when it
// stops: every push carries team.TTL, so they expire within about 9 s, after
// a crash just as after a clean stop.
//
// The teams are read once. Group descriptions are read again when the
// shared file changes (A36). If the configuration fails to resolve, the
// daemon logs why and sees no teams until it restarts.
//
// Every call the poll makes proves, once connected and before it sends
// anything, that the socket still names the daemon's own server (A3): a
// read answered by the replacement, or a push landing on it, would be the
// next daemon's business. So the poll is a client of its own, whose Dialed
// hook checks the identity; a failed check stops the poll (ErrHerdrGone).
//
// Each poll gives in its model, or none when it built none, and so wakes the
// dispatcher.
func (o Options) pollTeam(ctx context.Context, st *store.Store, ident Identity, cache *snapshotCache, header *headerCache, idle *team.IdleClock, starts *team.StartClock, views *viewSync, ready *atomic.Bool, in *inbox, n *notices) {
	teams, err := settings.Teams(o.Team.ConfigDir)
	if err != nil {
		o.Logger.Error().Err(err).Msg("team poll: herdr-agentisan.toml does not resolve. Fix it and restart the daemon to load teams")
	}
	cfg := teamConfigOf(teams, o.Team.Dashboard.Title)
	in.configure(cfg)
	tabs := make([]string, 0, len(cfg))
	for _, t := range cfg {
		tabs = append(tabs, t.Project)
	}
	o.Logger.Info().Strs("tabs_teams", tabs).Msg("team poll running")
	tp := teamPoll{
		cfg: cfg, warned: map[string]string{}, stages: &team.StageClock{}, idle: idle, starts: starts, cache: cache, header: header,
		models: newLaunchModels(), descriptions: newGroupDescriptions(o.Team.ConfigDir),
		slots: o.newSlotCounter(), bind: &binder{ready: ready},
		names: &workforce.NameWatch{}, notices: n, weekly: make(map[string]snapshot.Week),
	}
	onServer := o.onServer(ident)
	c := herdr.Client{SocketPath: o.HerdrSocket, Dialed: onServer}
	tick := time.NewTicker(o.Poll)
	defer tick.Stop()
	defer n.usageCalls.Wait()
	// last is the last model a poll built: the baseline status events are
	// diffed against. Nil until a poll lists both panes and workspaces, so
	// the first poll after a start emits nothing, and a poll that fails a
	// list never becomes the baseline (A21).
	var last *team.Model
	for {
		// Checked here as well as on every dial: a socket that is gone fails
		// the dial itself, before Dialed runs, and a failed dial is never
		// herdr_gone (ErrUnavailable, or ErrNotSent with the deadline that
		// ended it), which the poll logs and retries. This stops it at once
		// instead.
		err := onServer()
		var built *team.Model
		focused := ""
		tp.descriptions.refresh(o.Logger)
		// Read before the panes are listed, so a focus event the collector
		// records meanwhile wins over the list (A49).
		seen := views.focusSeen()
		if err == nil {
			built, focused, err = o.pushTeam(ctx, c, st, tp)
		}
		if err != nil {
			o.Logger.Info().Err(err).Msg("team poll stops: the daemon's herdr server is gone or was replaced")
			return
		}
		if built != nil {
			if last != nil && o.Team.Events != nil {
				o.Team.emitTransitions(ctx, *last, *built)
			}
			last = built
			views.polled(*built, focused, seen)
		}
		o.endPoll(ctx, tp.notices, in, built)
		if built != nil && n.usageReady {
			o.observeUsage(ctx, c, n, *built, tp.bind.unverified)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// pushTeam is one poll: it reads state.db's workers rows; lists panes,
// workspaces, tabs when teams are configured, and agents; reconciles the
// rows with the panes (A35), unless the rows or the agents could not be read;
// builds the model with the rows; caches every team's snapshot, each with its
// project's GitHub header (A29), its project's test slots, counted once for
// the poll (A31, A40), and its group descriptions (A36), and the workspaces
// each team holds (A24); pushes each team its `$team`;
// and pushes every agent pane its ctx display. A failed pane, workspace or tab
// list costs the poll; a failed agent list costs only the snapshots, which
// `$team` does not need, so the last ones built with names stay served, teams
// and index alike, and the ctx display of a pane herdr knows only by name; a
// failed push is logged and the others go on. It returns ErrHerdrGone, and
// pushes nothing more, once a call finds the socket no longer names the
// daemon's server.
// Each row carries its pane's launch model, which herdr is asked for only
// when the pane changed (A39), and the boss its agent process's start (A47).
// Each boss is told its team's status changes (A44) and the context levels
// its panes crossed, a ceiling with a toast for the user first (A33).
// The model it returns is nil when a pane, workspace or tab list failed and
// no model was built; agent names change neither which panes it holds nor
// their statuses, so a failed agent list still gives the status events their
// model. With the model it returns the workspace of the pane the list had
// focused, "" for none, which the agent view takes as focus (A49).
func (o Options) pushTeam(ctx context.Context, c herdr.Client, st *store.Store, tp teamPoll) (*team.Model, string, error) {
	// The rows are read before the panes: the workforce commands write a
	// row only once its pane exists, so every row read is one whose pane,
	// unless it closed, the list after holds, and the reconcile never takes
	// a pane opened between the two reads for one that is gone (A35).
	rows, rowsErr := st.Workers(ctx)
	if rowsErr != nil {
		// The counts need no logical id: push them, provisional ids and all.
		o.warnUnlessStopping(ctx, rowsErr, "team poll: read workers")
		rows = nil
	}
	panes, err := c.ListPanes(ctx)
	if err != nil {
		return nil, "", o.teamCallFailed(ctx, err, "team poll: list panes")
	}
	workspaces, err := c.ListWorkspaces(ctx)
	if err != nil {
		return nil, "", o.teamCallFailed(ctx, err, "team poll: list workspaces")
	}
	var tabs []herdr.TabInfo
	if len(tp.cfg) > 0 {
		if tabs, err = c.ListTabs(ctx); err != nil {
			return nil, "", o.teamCallFailed(ctx, err, "team poll: list tabs")
		}
	}
	o.warnIgnored(tp.cfg, workspaces, tp.warned)
	agents, agentsErr := c.ListAgents(ctx)
	if agentsErr != nil {
		if err := o.teamCallFailed(ctx, agentsErr, "team poll: list agents; the snapshot keeps its last names"); err != nil {
			return nil, "", err
		}
	}
	l := team.Layout{Workspaces: workspaces, Panes: panes, Agents: agents, Tabs: tabs}
	pp := paneProcesses{} // one process_info ask per pane this poll
	// A candidate pane can be the one herdr names a worker by, so a failed
	// agent list proves and loses nothing this poll.
	if rowsErr == nil && agentsErr == nil {
		if rows, err = o.reconcile(ctx, c, pp, st, tp.bind, l, rows); err != nil {
			return nil, "", err
		}
	}
	m := team.Build(l, tp.cfg, rows)
	m.PaneTerminals = make(map[string]string, len(panes))
	for _, pane := range panes {
		m.PaneTerminals[pane.PaneID] = pane.TerminalID
	}
	m.MissingLabels = tp.cfg.MissingLabels(l)
	m.WorkerRowsUnread = rowsErr != nil
	m.MaybeWorker = tp.bind.unverified
	now := o.Now()
	// The agents' starts come before anything reads ctx, a failed agent list
	// or not: a ctx reported before its pane's agent started is one an agent
	// before it left, and no reader sees it (A61).
	seats := agentPanes(m, panes)
	models, err := tp.models.refresh(ctx, c, pp, seats, o.Hooks.StartTime, now, o.Logger)
	if err != nil {
		return nil, "", err
	}
	// The boss's runtime is its agent process's (A47).
	runtimeStarts := tp.models.started(o.Hooks.StartedAt)
	started := tp.models.reportStarts(runtimeStarts)
	team.GateCtx(&m, started)
	weekly := tp.weeks(seats, started, now)
	tp.cache.mu.Lock()
	tp.cache.weeks = weekly
	tp.cache.mu.Unlock()
	tp.starts.Observe(m, started)
	// A pane's rest is pane.list's status, so a failed agent list does not
	// stop the idle clock, nor the notices of a status change.
	tp.idle.Observe(m, now)
	tp.notices.observe(ctx, m, agents, agentsErr == nil, now)
	o.observeCtx(ctx, c, tp.notices, m, now)
	tp.notices.usageReady = agentsErr == nil && rowsErr == nil
	if agentsErr == nil && rowsErr == nil {
		tp.notices.batch.Add(now, tp.names.Observe(m, rows, agents))
	}
	if agentsErr == nil {
		tp.stages.Observe(m, now)
		// A model the pane's agent reported wins over its launch model
		// while it is the current agent's (A56).
		models = team.CurrentModels(m, models, started)
		// The held locks are read once for every team, so a list that
		// changes mid-poll cannot give two teams two counts; each team
		// counts its own project's lock files (A40).
		slots := o.countSlots(tp.slots)
		fill := func(project string, s *snapshot.Snapshot) {
			s.Weekly = weekly
			tp.header.fill(project, s, now)
			setSlots(s, slots(project))
			team.FillModels(s, models)
			team.FillBossStart(s, runtimeStarts)
			team.Describe(s, tp.descriptions.of(project))
			o.fillBoardUnread(ctx, st, project, s)
		}
		if err := tp.cache.store(m, now, tp.stages, tp.idle, fill); err != nil {
			o.Logger.Error().Err(err).Msg("team poll: cache the snapshots; a team too large to serve keeps its last one")
		}
	}
	for _, t := range team.Tokens(m) {
		// Once ctx ends, each push fails before it dials.
		err := c.ReportWorkspaceMetadata(ctx, herdr.WorkspaceMetadata{
			WorkspaceID: t.Target.WorkspaceID,
			Source:      report.Source,
			Tokens:      map[string]string{team.Key: t.Value},
			TTLMillis:   uint64(team.TTL / time.Millisecond),
		})
		if errors.Is(err, ErrHerdrGone) {
			return nil, "", fmt.Errorf("push $team to %s: %w", t.Target.WorkspaceID, err)
		}
		if err != nil && ctx.Err() == nil {
			o.Logger.Warn().Err(err).Str("workspace", t.Target.WorkspaceID).Msg("push $team")
		}
	}
	if err := o.pushCtx(ctx, c, m, l, tp.idle, now); err != nil {
		return nil, "", err
	}
	focused, _ := focusedPane(panes)
	return &m, focused.WorkspaceID, nil
}

// pushCtx pushes every agent pane in l its ctx display (A28), its stage
// display at now by the stretches idle saw (A42) and, when a team in m
// places it, its place in the team, which the agent view sorts by (A28
// addendum), with `$team`'s source and TTL. A refused push, such as to
// a pane closed since the list, is logged and the others go on; it returns
// ErrHerdrGone, and pushes nothing more, once a call finds the socket no
// longer names the daemon's server.
func (o Options) pushCtx(ctx context.Context, c herdr.Client, m team.Model, l team.Layout, idle *team.IdleClock, now time.Time) error {
	for _, pt := range team.SidebarTokens(m, l, idle, now) {
		// Once ctx ends, each push fails before it dials.
		err := c.ReportPaneMetadata(ctx, herdr.PaneMetadata{
			PaneID:    pt.PaneID,
			Source:    report.Source,
			Tokens:    pt.Tokens,
			TTLMillis: uint64(team.TTL / time.Millisecond),
		})
		if errors.Is(err, ErrHerdrGone) {
			return fmt.Errorf("push the ctx display to %s: %w", pt.PaneID, err)
		}
		if err != nil && ctx.Err() == nil {
			o.Logger.Warn().Err(err).Str("pane", pt.PaneID).Msg("push the ctx display")
		}
	}
	return nil
}

// warnIgnored logs a tabs team's other workspaces labelled with its name,
// which are not part of the model, when they change rather than every poll.
func (o Options) warnIgnored(tabs []team.Tabs, workspaces []herdr.WorkspaceInfo, warned map[string]string) {
	for _, t := range tabs {
		_, ignored := t.Workspace(workspaces)
		key := strings.Join(ignored, "\x00")
		if key == warned[t.Project] {
			continue
		}
		warned[t.Project] = key
		if key != "" {
			o.Logger.Warn().Str("project", t.Project).Strs("ignored", ignored).
				Msg("team poll: more than one workspace has the team's label; only the first in the sidebar is the team")
		}
	}
}

// teamCallFailed is ErrHerdrGone for a call that found another server, and
// otherwise logs err and lets the next poll try again.
func (o Options) teamCallFailed(ctx context.Context, err error, msg string) error {
	if errors.Is(err, ErrHerdrGone) {
		return fmt.Errorf("%s: %w", msg, err)
	}
	o.warnUnlessStopping(ctx, err, msg)
	return nil
}

// warnUnlessStopping logs err unless the daemon is stopping, which ends every
// call in flight.
func (o Options) warnUnlessStopping(ctx context.Context, err error, msg string) {
	if ctx.Err() == nil {
		o.Logger.Warn().Err(err).Msg(msg)
	}
}

// weeks keeps each winner across polls, even after reset so an older
// reading with a later reset cannot return. Only live windows are published.
func (tp teamPoll) weeks(seats []herdr.PaneInfo, started map[string]time.Time, now time.Time) map[string]snapshot.Week {
	for _, p := range seats {
		var w snapshot.Week
		switch p.Agent {
		case "claude":
			u := report.ParseUsage(p.Tokens[report.UsageKey])
			if u == nil || u.SevenDay == nil || report.ValidModel(p.Tokens[report.ModelKey]) == "" {
				continue
			}
			w.Limit = *u.SevenDay
			w.ReportedAt, _ = report.ParseModelAt(p.Tokens[report.ModelAtKey])
		case "codex":
			w = report.ParseCodexWeek(p.Tokens[report.CodexWeekKey])
		default:
			continue
		}
		if w.ReportedAt.Before(started[p.PaneID]) || !w.ValidAt(now) {
			continue
		}
		old := tp.weekly[p.Agent]
		if cmp.Or(w.ReportedAt.Compare(old.ReportedAt), w.ResetsAt.Compare(old.ResetsAt), cmp.Compare(w.Used, old.Used)) > 0 {
			tp.weekly[p.Agent] = w
		}
	}
	live := maps.Clone(tp.weekly)
	maps.DeleteFunc(live, func(_ string, w snapshot.Week) bool { return !w.ValidAt(now) })
	return live
}
