// Package workforce is the boss's team commands (ADR-001 D11, A23), run by
// the daemon on a project's team (A19): team status, team up, worker spawn
// and worker retire. On a tabs team each worker is one tab in
// the team's workspace, labelled with its logical id, <short>-<type>-<n>,
// which is also its herdr agent name; the workers table binds that id to
// its pane (I1).
//
// The service never acts on its own (D1): it answers only when an op asks,
// and every op reads the configuration afresh, so an edit to
// herdr-agentisan.toml applies to the next one.
package workforce

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/abanna/herdr-agentisan/internal/debugger"
	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/preflight"
	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/skillinstall"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// Sentinel errors, one per refusal the boss can act on. The daemon answers
// each with its own code (daemon/workforce.go).
var (
	// ErrBadRequest means the request itself is wrong: a count below 1, no
	// group, or no way to tell which team is meant.
	ErrBadRequest = errors.New("bad request")
	// ErrUnknownProject means --project names no configured project.
	ErrUnknownProject = errors.New("no such project")
	// ErrConfig means herdr-agentisan.toml does not resolve for the project.
	ErrConfig = errors.New("the configuration does not resolve")
	// ErrUnknownWorker means retire's or handoff ready's target names no
	// worker or pane.
	ErrUnknownWorker = errors.New("no such worker")
	// ErrNotAWorker means retire's target is the boss's, not a worker's, or
	// handoff ready's is no agent pane in a team's group.
	ErrNotAWorker = errors.New("not a worker")
	// ErrPaneChanged means retire's pane no longer shows the terminal it
	// read, which herdr lists elsewhere, or handoff ready's no longer does:
	// nothing was closed or written, and a retry reads the panes afresh.
	ErrPaneChanged = errors.New("the pane changed since it was read")
	// ErrHandoffPending means retire would end a row whose handoff is still
	// pending, which would strand the handoff and hold the worker's inbox.
	ErrHandoffPending = errors.New("the worker's handoff is pending")
	// ErrHandoffTimeout means the worker wrote no handoff in time; its pane
	// stays open.
	ErrHandoffTimeout = errors.New("no handoff in time")
	// ErrHerdr means a herdr call failed.
	ErrHerdr = errors.New("herdr call failed")
	// ErrCallerUnverified means the command runs under Codex, but not in the
	// pane's own Codex, so its HERDR_PANE_ID and HERDR_AGENTISAN_WORKER may
	// be another session's (A64).
	ErrCallerUnverified = errors.New("the caller runs under Codex but not in its pane's own codex")
	// ErrUnknownGroup means the type is no worker group of the project.
	ErrUnknownGroup = errors.New("no such group")
	// ErrSlotCap means the spawn would take a group past its slots.
	ErrSlotCap = errors.New("slot cap reached")
	// ErrInvalidID means a worker's logical id is not a herdr agent name.
	ErrInvalidID = errors.New("logical id is not a valid herdr agent name")
	// ErrSpawnPrompt means every worker stopped at a named startup prompt,
	// every row was marked failed and herdr confirmed every close.
	ErrSpawnPrompt = errors.New("spawn stopped at startup")
	// ErrSpawnFailed means a worker did not come up. Cleanup can fail.
	ErrSpawnFailed = errors.New("spawn failed")
	// ErrPreflight means the repo fails a spawn precondition (D12, A34).
	ErrPreflight = errors.New("the spawn preflight failed")
)

// Defaults for the waits; Service fields of the same name override them.
const (
	// DefaultReadyPoll is how often spawn asks herdr whether an agent is up:
	// the herdr CLI's own 100 ms, relaxed for a daemon starting several.
	DefaultReadyPoll = 250 * time.Millisecond
	// DefaultBusyWindow is how long spawn retries a busy pane: the herdr
	// CLI's 2 s is short for a fresh shell on a loaded machine.
	DefaultBusyWindow = 10 * time.Second
	// DefaultHandoffPoll is how often retire --after-handoff looks for the
	// worker's handoff token.
	DefaultHandoffPoll = 2 * time.Second
	// agentStartTimeout is herdr's own startup timeout for agent.start:
	// over 3 s and at most 300 s (src/app/agents.rs:202-209).
	agentStartTimeout    = 90 * time.Second
	minAgentStartTimeout = 3*time.Second + time.Millisecond
)

// Service runs the workforce ops. The daemon holds one; its lock serializes
// every change to a team.
type Service struct {
	// Herdr reaches the daemon's own server. The daemon gives one whose
	// Dialed hook proves the server's identity on every call (A3).
	Herdr herdr.Client
	Store *store.Store
	// ConfigDir holds herdr-agentisan.toml.
	ConfigDir string
	// LookupEnv and Stat are settings.Load's; nil means the real ones.
	LookupEnv func(string) (string, bool)
	Stat      func(string) (fs.FileInfo, error)
	// Weekly reads the last poll's subscription reports for status only (A88).
	Weekly func() map[string]snapshot.Week
	// Idle is the poll's idle clock, for team status.
	Idle *team.IdleClock
	// Starts is the poll's agent starts, which gate team status's ctx (A61);
	// nil gates nothing.
	Starts *team.StartClock
	// Delivery is the daemon's delivery for a team's boss (A74), which the
	// unnamed-boss warning follows; nil follows the typed path's name rule.
	Delivery func(project string) notice.Delivery
	// BossRoute reads the same running decision as daemon health.
	BossRoute func(project string) (boss, mode, provider string)
	// MaybeWorker reports whether the poll holds a boss's mail because pane
	// may be a live worker's (#370); nil holds none.
	MaybeWorker func(pane string) bool
	// Rotations are the same startup thresholds the daemon uses for notices.
	Rotations settings.RotationSettings
	// Now is the clock rows are stamped and idle times read with; nil means
	// time.Now.
	Now func() time.Time
	// StartTime returns a process's start time, in the units a workers row
	// records its shell's in: the team poll's own hook, so retire proves a
	// worker's shell on a pane as the poll's re-key does (A35). nil proves
	// nothing, as the poll re-keys nothing without one.
	StartTime func(pid int) (uint64, error)
	// Preflight is the check a spawn's repo must pass before any pane opens
	// (A34); nil means preflight.HostCheck.
	Preflight preflight.Check
	// CodexHooks reports whether Codex's ctx hooks are installed; nil
	// checks nothing. A Codex spawn without them warns (A22, A43).
	CodexHooks func() (bool, error)
	// CodexTurnHooks reports whether Codex's turn hooks are installed; nil
	// checks nothing. A Codex spawn without them warns (A42, A43).
	CodexTurnHooks func() (bool, error)
	// Debugger is what a debugger worker's launch names besides the
	// project's repo, the config dir and the env file it names (A32): the
	// plugin's checkout and binary, and the daemon's directory. Without a
	// checkout and a binary, a debugger spawn is refused. The checkout also
	// holds the Claude plugin of a command with its own --settings (#239).
	Debugger debugger.Launch
	// Routed records each routing decision a spawn opens workers on,
	// applied or not (A50); nil records nothing. The daemon sends it as a
	// workflow event and logs it.
	Routed func(context.Context, Routed)
	// Jev is what a spawn asks Jev through, while [routing.jev] is enabled
	// (A57); nil asks nothing, and a decision that would ask keeps
	// jev_disabled. The daemon gives one.
	Jev JevAsker
	// HandoffSteps records each step the boss's commands take a handoff
	// through (A33); nil records nothing. The daemon sends it as a workflow
	// event.
	HandoffSteps func(context.Context, HandoffStep)
	// Dashboard is the plugin pane team up opens as a team's dashboard; zero
	// opens none (A18, A23).
	Dashboard DashboardPane
	// ReadyPoll, BusyWindow and HandoffPoll override the defaults above.
	ReadyPoll, BusyWindow, HandoffPoll time.Duration

	mu sync.Mutex
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// preflight runs the spawn preflight on repo.
func (s *Service) preflight(ctx context.Context, repo string) error {
	check := s.Preflight
	if check == nil {
		check = preflight.HostCheck
	}
	if err := check(ctx, repo); err != nil {
		return fmt.Errorf("%w: %w", ErrPreflight, err)
	}
	return nil
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// sleep waits d, or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err() //nolint:wrapcheck // the caller wraps with what it waited for
	case <-t.C:
		return nil
	}
}

// ignoreGone is err, unless it says the row is not live any more: another op
// ended it first, which is no failure of this one.
func ignoreGone(err error) error {
	if errors.Is(err, store.ErrNoWorker) {
		return nil
	}
	return err
}

// Selector picks the team an op acts on: Project when set, else the tabs
// team whose workspace holds CallerPane, else the only tabs team.
type Selector struct {
	Project string `json:"project,omitempty"`
	// CallerPane is the current id of the pane the command runs in, as
	// FindCallerPane confirmed it, or "": the op looks it up as is.
	CallerPane string `json:"caller_pane,omitempty"`
}

// FindCallerPane is the current id of the pane the command runs in, or ""
// when nothing confirms one: HERDR_PANE_ID counts only as report.ResolvePane
// confirms it, by a process in the command's own lineage, since herdr can
// reissue a closed workspace's ids to new panes. A failing herdr is ErrHerdr.
//
// First, without asking herdr, a command run under Codex must be run by the
// pane's own Codex (report's CheckCallerHost), else it is ErrCallerUnverified
// (A64): under the shared app-server its lineage runs through the pane that
// started the daemon, which ResolvePane would confirm. One in Codex's network
// sandbox whose walk shows no Codex, as the sandbox's pid namespace hides it,
// also wraps CheckReach's report.ErrCodexSandboxed, so it is told why and
// who to ask, as a sandboxed dial that failed is (A25), not to start Codex
// with --no-daemon: it could not reach herdr or the daemon anyway.
func FindCallerPane(ctx context.Context, h report.PaneFinder, pane report.Pane) (string, error) {
	if err := pane.CheckCallerHost(); err != nil {
		if sandboxed := CheckReach(pane); sandboxed != nil && errors.Is(err, report.ErrNoCodexHost) {
			return "", fmt.Errorf("%w: %w: %w", sandboxed, ErrCallerUnverified, err)
		}
		if pane.CodexNetworkSandboxed && pane.SandboxHint != "" {
			return "", fmt.Errorf("%w: %s: %w", ErrCallerUnverified, pane.SandboxHint, err)
		}
		return "", fmt.Errorf("%w: start Codex with --no-daemon, and run the command outside its sandbox: %w", ErrCallerUnverified, err)
	}
	if pane.PaneID == "" || pane.Lineage == nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, herdr.CallTimeout)
	defer cancel()
	id, err := report.ResolvePane(ctx, h, pane)
	switch {
	case errors.Is(err, report.ErrPaneUnresolved), errors.Is(err, report.ErrAmbiguousPane):
		return "", nil
	case err != nil:
		return "", herdrFailed("find the caller's pane", err)
	}
	return id, nil
}

// Caller is who a command runs as: its pane, as FindCallerPane confirms it,
// or "", and its HERDR_AGENTISAN_WORKER, or "".
type Caller struct {
	Pane   string
	Worker string
}

// FindCaller is the command's caller: its pane, as FindCallerPane confirms
// it, and its HERDR_AGENTISAN_WORKER through lookup (os.LookupEnv in
// production), read only once the pane's check passed. A command whose
// HERDR_PANE_ID may be another session's has that session's variable too,
// so an ErrCallerUnverified caller is neither (A64).
func FindCaller(ctx context.Context, h report.PaneFinder, pane report.Pane, lookup func(string) (string, bool)) (Caller, error) {
	id, err := FindCallerPane(ctx, h, pane)
	if err != nil {
		return Caller{}, err
	}
	worker, _ := lookup(WorkerEnv)
	return Caller{Pane: id, Worker: worker}, nil
}

// SelectorFor is the team a command means: project when set, without asking
// herdr; else the caller's pane, as FindCallerPane confirms it. A caller it
// cannot verify (ErrCallerUnverified) confirms no pane, so the op takes its
// fallbacks, as for a caller in no pane: the pane that started Codex's daemon
// never chooses the team, though the only tabs team may be its (A64).
func SelectorFor(ctx context.Context, h report.PaneFinder, project string, pane report.Pane) (Selector, error) {
	if project != "" {
		return Selector{Project: project}, nil
	}
	caller, err := FindCallerPane(ctx, h, pane)
	if errors.Is(err, ErrCallerUnverified) {
		return Selector{}, nil
	}
	return Selector{CallerPane: caller}, err
}

// layout is herdr's answers one op works from, with the title herdr gives
// the plugin's dashboard pane when prefix+d opens it, which a tabs team
// leaves out (layout.resolver).
type layout struct {
	team.Layout
	dashboardTitle string
}

// readLayout lists everything an op needs from herdr.
func (s *Service) readLayout(ctx context.Context) (layout, error) {
	panes, err := s.Herdr.ListPanes(ctx)
	if err != nil {
		return layout{}, herdrFailed("list panes", err)
	}
	workspaces, err := s.Herdr.ListWorkspaces(ctx)
	if err != nil {
		return layout{}, herdrFailed("list workspaces", err)
	}
	tabs, err := s.Herdr.ListTabs(ctx)
	if err != nil {
		return layout{}, herdrFailed("list tabs", err)
	}
	agents, err := s.Herdr.ListAgents(ctx)
	if err != nil {
		return layout{}, herdrFailed("list agents", err)
	}
	return layout{Layout: team.Layout{Workspaces: workspaces, Panes: panes, Tabs: tabs, Agents: agents}, dashboardTitle: s.Dashboard.Title}, nil
}

func herdrFailed(what string, err error) error {
	return fmt.Errorf("%w: %s: %w", ErrHerdr, what, err)
}

// pane is the pane with id, if herdr lists it.
func (l layout) pane(id string) (herdr.PaneInfo, bool) {
	i := slices.IndexFunc(l.Panes, func(p herdr.PaneInfo) bool { return p.PaneID == id })
	if i < 0 {
		return herdr.PaneInfo{}, false
	}
	return l.Panes[i], true
}

// tabLabel is the label of the tab with id; "" when herdr lists none.
func (l layout) tabLabel(id string) string {
	i := slices.IndexFunc(l.Tabs, func(t herdr.TabInfo) bool { return t.TabID == id })
	if i < 0 {
		return ""
	}
	return l.Tabs[i].Label
}

// teams reads every configured team, as the daemon's poll does, but afresh.
func (s *Service) teams() ([]settings.Team, error) {
	teams, err := settings.Teams(s.ConfigDir)
	if err != nil {
		return nil, configFailed(err)
	}
	return teams, nil
}

// configFailed is ErrConfig, keeping settings' own sentinel in the chain:
// settings.ErrBypassesAgentisan stays a D12 refusal of its own.
func configFailed(err error) error {
	return fmt.Errorf("%w: %w", ErrConfig, err)
}

// selectTeam picks an explicit project, the caller's team by workspace,
// or the sole configured team.
func selectTeam(sel Selector, teams []settings.Team, l layout) (settings.Team, error) {
	if sel.Project != "" {
		i := slices.IndexFunc(teams, func(t settings.Team) bool { return t.Project == sel.Project })
		if i < 0 {
			return settings.Team{}, fmt.Errorf("%w: %q; configured: %s", ErrUnknownProject, sel.Project, names(teams))
		}
		return teams[i], nil
	}
	if p, ok := l.pane(sel.CallerPane); ok {
		for _, t := range teams {
			if id, _ := tabsOf(t).Workspace(l.Workspaces); id == p.WorkspaceID {
				return t, nil
			}
		}
	}
	if len(teams) == 1 {
		return teams[0], nil
	}
	return settings.Team{}, fmt.Errorf("%w: pass --project: the caller's pane is in no team's workspace, and the tabs teams are %s", ErrBadRequest, names(teams))
}

func names(teams []settings.Team) string {
	if len(teams) == 0 {
		return "none"
	}
	out := make([]string, 0, len(teams))
	for _, t := range teams {
		out = append(out, t.Project)
	}
	return strings.Join(out, ", ")
}

func tabsOf(t settings.Team) team.Tabs {
	return team.Tabs{Project: t.Project, Short: t.Short, Color: t.Color}
}

// resolver finds the team in the layout and excludes its dashboard pane.
func (l layout) resolver(t settings.Team) team.Tabs {
	r := tabsOf(t)
	r.DashboardTitle = l.dashboardTitle
	return r
}

// profile resolves the project's profile, repo and D12 checks included.
func (s *Service) profile(project string) (*settings.Profile, error) {
	res, err := settings.Load(settings.LoadOptions{ConfigDir: s.ConfigDir, Project: project, LookupEnv: s.LookupEnv, Stat: s.Stat})
	if err != nil {
		return nil, configFailed(err)
	}
	return res.Profile, nil
}

// recorded resolves a team as its slots count it (#254): each pane a live
// row of the team binds is in its row's group, wherever its tab is, even with
// no workspace for the team. A pane any live row binds, another team's too, is
// not in its tab's group. The boss's place keeps every pane in its tab.
type recorded struct {
	team.Tabs
	rows []store.Worker
}

// Resolve places the panes as Tabs does, then the recorded workers.
func (r recorded) Resolve(l team.Layout) team.Resolution {
	bound, group := team.Bindings(r.rows), map[string]string{}
	for _, w := range r.rows {
		if w.Project == r.Project && bound[w.TerminalID] == w.LogicalID {
			group[w.TerminalID] = w.Group
		}
	}
	out := r.Tabs.Resolve(l)
	for i, pl := range out.Places {
		if !pl.Boss {
			out.Places[i].Panes = slices.DeleteFunc(pl.Panes, func(p herdr.PaneInfo) bool { return bound[p.TerminalID] != "" })
		}
	}
	for _, p := range l.Panes {
		if g := group[p.TerminalID]; g != "" {
			out.Places = append(out.Places, team.Place{Project: r.Project, Group: g, Target: team.Target{WorkspaceID: p.WorkspaceID}, Panes: []herdr.PaneInfo{p}})
		}
	}
	return out
}

// state is one tabs team as an op finds it.
type state struct {
	team    settings.Team
	profile *settings.Profile
	layout  layout
	// workspace is the team's workspace; "" when it has none yet.
	workspace string
	model     team.Project
	reserved  []string
}

// resolver is the team's resolver.
func (st state) resolver() team.Tabs { return tabsOf(st.team) }

// resolve finds the tabs team sel names and its profile, reading only.
func (s *Service) resolve(ctx context.Context, sel Selector) (settings.Team, *settings.Profile, layout, error) {
	teams, err := s.teams()
	if err != nil {
		return settings.Team{}, nil, layout{}, err
	}
	l, err := s.readLayout(ctx)
	if err != nil {
		return settings.Team{}, nil, layout{}, err
	}
	t, err := selectTeam(sel, teams, l)
	if err != nil {
		return settings.Team{}, nil, layout{}, err
	}
	p, err := s.profile(t.Project)
	if err != nil {
		return settings.Team{}, nil, layout{}, err
	}
	return t, p, l, nil
}

// load reads one team's state. Changes require a fresh read under the
// workforce lock.
func (s *Service) load(ctx context.Context, sel Selector) (state, error) {
	t, p, l, err := s.resolve(ctx, sel)
	if err != nil {
		return state{}, err
	}
	// Only spawn and team up load, so they alone ask for the plugin here.
	if err := p.AskPlugin(); err != nil {
		return state{}, configFailed(err)
	}
	return s.stateOf(ctx, t, p, l)
}

// stateOf builds the team's model from l and the live rows.
func (s *Service) stateOf(ctx context.Context, t settings.Team, p *settings.Profile, l layout) (state, error) {
	rows, err := s.Store.Workers(ctx)
	if err != nil {
		return state{}, fmt.Errorf("read workers: %w", err)
	}
	reserved, err := s.Store.ReservedIDs(ctx)
	if err != nil {
		return state{}, fmt.Errorf("read reserved ids: %w", err)
	}
	st := state{team: t, profile: p, layout: l, reserved: reserved}
	st.workspace, _ = st.resolver().Workspace(l.Workspaces)
	m := team.Build(l.Layout, recorded{st.resolver(), rows}, rows)
	if i := slices.IndexFunc(m.Projects, func(pr team.Project) bool { return pr.Name == t.Project }); i >= 0 {
		st.model = m.Projects[i]
	}
	return st, nil
}

// groupOrder is the order groups are reported in: those order names first,
// in that order, then the rest by name.
func groupOrder(names, order []string) []string {
	rest := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(order, n) })
	slices.Sort(rest)
	out := make([]string, 0, len(names))
	for _, n := range order {
		if slices.Contains(names, n) {
			out = append(out, n)
		}
	}
	return append(out, rest...)
}

// configured is the profile's worker types, by name: every group but one
// that only describes, which is no worker type (A36).
func configured(p *settings.Profile) []string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(p.Groups)) {
		if !p.Groups[name].DescribesOnly {
			out = append(out, name)
		}
	}
	return out
}

// CheckRequest always names a project. There is no caller or sole-team fallback.
type CheckRequest struct {
	Project string `json:"project"`
}

// CheckRow is one independent finding, including the cost of a missing prerequisite.
type CheckRow struct {
	Check  string `json:"check"`
	State  string `json:"state"`
	Detail string `json:"detail"`
	Impact string `json:"impact"`
	Next   string `json:"next"`
}

const fine, missing, unknown = "fine", "missing", "unknown"

// Check reports setup without launching a worker or contacting a boss.
func (s *Service) Check(ctx context.Context, project string) ([]CheckRow, error) {
	if strings.TrimSpace(project) == "" {
		return nil, fmt.Errorf("%w: team check requires --project", ErrBadRequest)
	}
	quote := func(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
	file := filepath.Join(cmp.Or(s.ConfigDir, "$HERDR_PLUGIN_CONFIG_DIR"), settings.FileName)
	const restart = "herdr plugin action invoke nerdsrun.agentisan.daemon-restart"
	validate := "herdr-agentisan config resolve --config-dir " + quote(cmp.Or(s.ConfigDir, "DIR"))
	const retry = "Fix the project row first, then run herdr-agentisan team check --project NAME using the workspace label for NAME"
	rows := []CheckRow{
		{"project", unknown, "", "Without a valid profile, team up and worker spawn fail", "Correct the settings in " + file + ", then run " + validate + " && " + restart},
		{"boss", unknown, "Need the project short name", "The boss may miss messages", retry},
		{"delivery", unknown, "Need the configured boss", "Messages may be held or typed into a form", retry},
		{"tdaddy", unknown, "Need the repo path", "A failed Go preflight blocks team up and worker spawn", retry},
		{"skill", unknown, "Need the repo path", "The boss may follow different instructions for workers and board mail", retry},
	}
	if !settings.ValidProjectName(project) {
		rows[0].State, rows[0].Detail = missing, fmt.Sprintf("%q is not a valid project name in %s", project, file)
		rows[0].Next = fmt.Sprintf("Choose 1 to %d characters from a-z, 0-9 and hyphens, starting with a letter or digit. Relabel the workspace and run herdr-agentisan team check --project NAME using the chosen name for NAME", settings.MaxProjectName)
		return rows, nil
	}
	teams, err := s.teams()
	if err != nil {
		rows[0].Detail = err.Error()
		return rows, nil //nolint:nilerr // the project row reports the settings error
	}
	t, err := selectTeam(Selector{Project: project}, teams, layout{})
	if err != nil {
		rows[0].State, rows[0].Detail = missing, err.Error()+" in "+file
		rows[0].Next = "In " + file + " set schema_version = 1 at the top if new. Under [projects." + settings.FormatValue(project) + "] set short to a unique code and repo to an absolute path. Run " + validate + " --project " + quote(project) + " && " + restart
		return rows, nil //nolint:nilerr // an unknown project gets setup steps
	}
	var repo string
	res, err := settings.Load(settings.LoadOptions{InspectedRepo: &repo, ConfigDir: s.ConfigDir, Project: project, LookupEnv: s.LookupEnv, Stat: s.Stat})
	rows[0].Detail = project + " has short name " + t.Short + " and repo " + cmp.Or(repo, "(unverified)")
	switch {
	case err != nil:
		rows[0].State, rows[0].Detail = missing, rows[0].Detail+". "+err.Error()
		rows[0].Next = "Correct the named setting. For a missing Agentisan bundle, follow “Cold start” in the agentisan-skills README from the project root. Run " + validate + " --project " + quote(project) + " && " + restart
	case res.Profile.Plugin:
		rows[0].Detail += ". No " + settings.BundleMarker + " there, and team check asks no plugin"
		rows[0].Next = "Without the plugin, follow “Cold start” in the agentisan-skills README for the bundle. Run " + validate + " --project " + quote(project) + " && " + restart
	default:
		rows[0].State, rows[0].Impact, rows[0].Next = fine, "", ""
	}
	agent := cmp.Or(s.checkBoss(ctx, t, &rows[1]), s.checkDelivery(t, &rows[2], file, restart))
	if repo == "" {
		return rows, nil
	}
	const before = "Before starting workers, verify these unchecked items. " +
		"Missing tracker access can stop coding. Verify the installed coding skill can read the named issue. " +
		"A rejected test command can leave suites unverified. Check the exact wrapper with the installed coding skill. " +
		"A heavy job can exhaust memory. Verify its launcher enforces a limit before running it. " +
		"Codex asks once per folder whether to trust it. Before the first Codex worker starts, " +
		"the user runs codex --no-daemon once in a herdr pane in the project's repo and answers the prompt. " +
		"For the dashboard, set up the turn hooks and tell each worker to end every turn with " +
		"item: <id> followed immediately by BOSS: <stage> on the last line. With no boss, the last line is STATUS: <stage>."
	if rows[0].Next != "" {
		rows[0].Next += "\n"
	}
	rows[0].Next += before
	td, skill := &rows[3], &rows[4]
	if err := s.preflight(ctx, repo); err != nil {
		td.Detail, td.Next = err.Error(), ""
		if errors.Is(err, preflight.ErrTdaddyTasks) {
			td.State, td.Next = missing, "Fix or add tdaddy:index and tdaddy:impact in the Taskfile in "+quote(repo)+". Run task --list-all there."
		}
		if errors.Is(err, preflight.ErrTdaddyMissing) {
			td.State, td.Next = missing, strings.TrimSpace(td.Next+" Make tdaddy --version work in "+quote(repo)+" on herdr's PATH. After PATH changes run "+restart)
		}
		td.Next = cmp.Or(td.Next, "Check access to "+quote(repo)+" and its go.mod.")
	} else {
		*td = CheckRow{Check: "tdaddy", State: fine, Detail: "Go spawn preflight found no blocker"}
	}
	if agent == "codex" {
		skill.Detail, skill.Next = "herdr-workforce not checked for Codex", "Check .agents/skills in the repo and ~/.agents/skills for herdr-workforce"
		return rows, nil
	}
	personal, homeErr := settings.ExpandHome("~/.claude/skills/"+skillinstall.Name, s.LookupEnv)
	_, statErr := os.Lstat(personal)
	install := "herdr-agentisan skill install --project-dir " + quote(repo)
	switch comparison := skillinstall.Compare(repo); {
	case homeErr != nil || !errors.Is(statErr, fs.ErrNotExist):
		skill.Detail, skill.Next = "Found a personal Claude skill path at "+personal, "Check /skills in Claude before changing the project copy"
		if statErr != nil {
			skill.Detail = "Cannot check personal Claude skill folder: " + cmp.Or(homeErr, statErr).Error()
		}
	case comparison == "absent":
		skill.State, skill.Detail, skill.Next = missing, "No project copy of herdr-workforce for Claude", install
	case comparison == "equal" && agent == "":
		skill.Detail, skill.Next = "The project's Claude herdr-workforce files match, but the boss agent is unseen", "Verify the boss row, then rerun team check to identify the agent"
	case comparison == "equal":
		*skill = CheckRow{Check: "skill", State: fine, Detail: "The project's Claude herdr-workforce files match this plugin. No personal copy at " + personal + " (daemon HOME only, other homes and custom settings unchecked)"}
	case comparison == "different":
		skill.Detail = "The project's herdr-workforce files differ from this plugin"
		skill.Next = "Move " + quote(repo+"/.claude/skills/"+skillinstall.Name) + " to a backup outside .claude/skills, then run " + install + ". Reapply any local edits from the backup."
	default:
		skill.Detail = comparison
		skill.Next = "Check permissions in " + quote(repo+"/.claude/skills") + " and replace links with plain directories or files"
	}
	return rows, nil
}

const renameWorkspace = "First find your team's workspace with herdr workspace list, then run herdr workspace rename <workspace> "

// MissingLabel explains how to restore an exact match.
func MissingLabel(project string) string {
	return "No workspace labelled " + project + ". " + renameWorkspace + project
}

func (s *Service) checkBoss(ctx context.Context, t settings.Team, r *CheckRow) string {
	boss := tabsOf(t).BossTab()
	r.Next = "Restore access to herdr and worker state, then run herdr-agentisan team status"
	l, layoutErr := s.readLayout(ctx)
	workers, workerErr := s.Store.Workers(ctx)
	if err := errors.Join(layoutErr, workerErr); err != nil {
		r.Detail = err.Error()
		return ""
	}
	ws, ignored := tabsOf(t).Workspace(l.Workspaces)
	r.State, r.Detail = missing, "No eligible pane named "+boss+" in tab "+boss
	r.Next = "Run herdr pane list. Verify the boss's own pane ID, then run herdr agent rename <verified ID> " + boss
	if ws == "" {
		r.Detail = "No workspace labelled " + t.Project
		r.Next = renameWorkspace + t.Project + ". Label the boss tab " + boss + ". " + r.Next
	} else if !slices.ContainsFunc(l.Tabs, func(tab herdr.TabInfo) bool { return tab.WorkspaceID == ws && tab.Label == boss }) {
		r.Detail, r.Next = "No tab labelled "+boss+" in "+t.Project, "Label the boss tab "+boss+". "+r.Next
	}
	for _, a := range l.Agents {
		if a.Name != boss {
			continue
		}
		p, ok := l.pane(a.PaneID)
		tab := l.tabLabel(p.TabID)
		holder := boss + " is on pane " + a.PaneID + " in workspace " + p.WorkspaceID + ", tab " + tab
		switch id := team.Bindings(workers)[p.TerminalID]; {
		case !ok || s.MaybeWorker != nil && s.MaybeWorker(a.PaneID):
			r.Next = "Verify the worker binding with herdr-agentisan team status before renaming any pane"
			r.State, r.Detail = unknown, "Pane "+a.PaneID+" could not be verified and may belong to a worker"
			if ws == "" {
				r.Detail += ". No workspace labelled " + t.Project
				r.Next += ". " + renameWorkspace + t.Project
			}
		case id != "":
			r.Detail += ". " + holder + " belongs to worker " + id
			r.Next = "Verify the worker with herdr-agentisan team status. Only if the binding is confirmed, run herdr agent rename " + a.PaneID + " " + id + ". " + r.Next
		case ws == "" || p.WorkspaceID != ws || tab != boss || l.resolver(t).Dashboard(p):
			r.Detail += ". " + holder
			r.Next = "If " + a.PaneID + " is the boss, correct its workspace and tab labels or move it to workspace " + t.Project + ", tab " + boss + ". Keep its name and stop here. " +
				"Only if you verify it is another session and not a worker, run herdr agent rename " + a.PaneID + " <its own unused name>. Then follow these steps for the boss. " + r.Next
		case p.Agent == "":
			r.Detail, r.Next = holder+" but no agent was detected", "Start the boss agent in its verified pane"
		default:
			*r = CheckRow{Check: "boss", State: fine, Detail: holder + " running " + p.Agent}
			r.Next = "Before team up, opening the dashboard or the first boss shift, set the name once by hand even if it already matches. " + renameWorkspace + t.Project
			if len(ignored) != 0 {
				r.Next = "Several workspaces have this label. Only the first in sidebar order counts. Verify which one belongs to your team."
			}
			return p.Agent
		}
		break
	}
	return ""
}

// bossRoute is the daemon's route for t's own boss, whose name is empty when
// there is none. atForm says that its typed mail can answer an open form (#361).
func (s *Service) bossRoute(t settings.Team) (boss, mode, provider string, atForm bool) {
	if s.BossRoute != nil {
		boss, mode, provider = s.BossRoute(t.Project)
	}
	if boss != tabsOf(t).BossTab() {
		return "", "", "", false
	}
	return boss, mode, provider, mode == "typed" && provider == notice.ClaudeAgent
}

func (s *Service) checkDelivery(t settings.Team, r *CheckRow, file, restart string) string {
	r.Detail, r.Next = "No matching daemon route. Validate settings and restart after edits.", restart
	boss, mode, provider, atForm := s.bossRoute(t)
	if boss == "" {
		return ""
	}
	r.Detail = boss + " " + mode + " (last agent: " + cmp.Or(provider, "unseen") + ")"
	switch {
	case mode == "board":
		r.State, r.Impact, r.Next = fine, "", "Run herdr-agentisan board wait in the background, then herdr-agentisan board read. "+
			"To test the wake-up hooks by hand, have the boss stop any board wait (it would wake the boss without them), end a turn "+
			"and sit idle. Run herdr-agentisan send "+boss+" 'wake-up test' in a herdr pane of another tab. The boss should start "+
			"a turn by itself within about 10 seconds and mention the unread post. If send answers queued and no turn starts, the hooks are "+
			"not set up or not running: https://github.com/abanna/herdr-agentisan#report-item-and-stage-from-every-turn"
	case atForm:
		r.State, r.Impact = missing, "Typed mail can answer an open form"
		r.Next = "Set delivery = 'board' under [projects." + settings.FormatValue(t.Project) + ".notices] in " + file + ", then run " + restart
	case mode == "typed" && provider != "":
		*r = CheckRow{Check: "delivery", State: fine, Detail: r.Detail + ". Typed mail can answer an open form. Only Claude gets board delivery."}
	default:
		r.Next = "Start the named boss, then herdr-agentisan daemon health --json"
	}
	return provider
}
