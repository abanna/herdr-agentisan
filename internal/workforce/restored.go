package workforce

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// Retire's word to the boss on tabs (GitHub #217).
const (
	msgRestoredClosed = "Worker row retired. Restored tab closed."
	msgNoTabClosed    = "Worker row retired. No tab was closed."
	msgAlreadyRetired = "Worker was already retired. No tab was closed by this request."
)

// shells are bare shells' names, which a program exec'd in their place lacks.
var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true, "mksh": true, "tcsh": true, "csh": true}

// retireRestored is retire --close-restored (GitHub #217): it closes the
// eligible pane, confirms its tab went, then ends the lost row, all under
// the workforce lock. A refusal never falls through to a row-only retire.
func (s *Service) retireRestored(ctx context.Context, req RetireRequest) (RetireResult, error) {
	var terminal string
	if json.Unmarshal(req.CloseRestored, &terminal) != nil || terminal == "" || req.AfterHandoff {
		//nolint:revive,staticcheck // #217's reply text: sentences the boss reads, as the owner approved them
		return RetireResult{}, fmt.Errorf("%w: Use --close-restored with a current terminal ID from team status and without --after-handoff.", ErrBadRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.Store.Workers(ctx)
	if err != nil {
		return RetireResult{}, fmt.Errorf("read workers: %w", err)
	}
	i := slices.IndexFunc(rows, func(r store.Worker) bool { return r.LogicalID == req.Target })
	if i < 0 {
		old, err := s.Store.WorkerRow(ctx, req.Target)
		if err != nil {
			return RetireResult{}, fmt.Errorf("%w: %q has no live row: %w", ErrUnknownWorker, req.Target, err)
		}
		return RetireResult{ID: req.Target, PaneID: old.PaneID, Outcome: OutcomeAlreadyRetired, Message: msgAlreadyRetired}, nil
	}
	p, err := s.restoredPane(ctx, rows[i], rows, terminal)
	if err != nil {
		return RetireResult{}, err
	}
	if err := s.Herdr.ClosePane(ctx, p.PaneID); err != nil {
		return RetireResult{}, herdrFailed("Could not confirm that the restored tab closed. The worker row was left lost. Refresh team status before retrying. Close "+p.PaneID, err)
	}
	tabs, err := s.Herdr.ListTabs(ctx)
	if err != nil {
		return RetireResult{}, herdrFailed("Could not confirm that the restored tab closed. The worker row was left lost. Refresh team status before retrying. List tabs", err)
	}
	if slices.ContainsFunc(tabs, func(t herdr.TabInfo) bool { return t.TabID == p.TabID }) {
		//nolint:revive,staticcheck // #217's reply text: sentences the boss reads, as the owner approved them
		return RetireResult{}, fmt.Errorf("%w: The selected pane closed, but the tab is still open. The worker row was left lost. Refresh team status.", ErrPaneChanged)
	}
	if err := ignoreGone(s.Store.EndWorker(ctx, rows[i], store.StatusRetired, s.now())); err != nil {
		return RetireResult{}, fmt.Errorf("%w: Restored tab closed. Could not confirm worker row retirement. Refresh team status before retrying: %w", store.ErrStore, err)
	}
	return RetireResult{ID: req.Target, PaneID: p.PaneID, Changed: true, Outcome: OutcomeRetired, Message: msgRestoredClosed}, nil
}

// restoredPane is the pane showing terminal while it is lost row's restored
// shell: the sole pane of the one tab labelled row's id in its team's
// workspace; no agent, registration or row's agent name; a shell by name, argv bare,
// alone at its foreground, childless, no live row's shell or binding; no
// handoff of row or onto it; row's old terminal gone. Else ErrHandoffPending
// for a handoff, else ErrPaneChanged. Only the boss's choice says who made it.
func (s *Service) restoredPane(ctx context.Context, row store.Worker, rows []store.Worker, terminal string) (herdr.PaneInfo, error) {
	//nolint:revive,staticcheck // #217's reply text: sentences the boss reads, as the owner approved them
	refused := fmt.Errorf("%w: Selected terminal is not an eligible restored shell for %s. No tab was closed. The worker row was left lost. Refresh team status.", ErrPaneChanged, row.LogicalID)
	//nolint:revive,staticcheck // #217's reply text: sentences the boss reads, as the owner approved them
	guarded := fmt.Errorf("%w: A worker handoff protects this row or pane. No tab was closed. The worker row was left lost.", ErrHandoffPending)
	pending, err := s.Store.PendingHandoffs(ctx)
	if err != nil {
		return herdr.PaneInfo{}, fmt.Errorf("read pending handoffs: %w", err)
	}
	if heldBy(pending, row.LogicalID) != nil {
		return herdr.PaneInfo{}, guarded
	}
	teams, err := s.teams()
	if err != nil {
		return herdr.PaneInfo{}, err
	}
	l, err := s.readLayout(ctx)
	if err != nil {
		return herdr.PaneInfo{}, err
	}
	p, listed := byTerminal(l.Panes, terminal)
	_, oldListed := byTerminal(l.Panes, row.TerminalID)
	i := slices.IndexFunc(teams, func(t settings.Team) bool { return t.Project == row.Project })
	if row.Status != store.StatusLost || !listed || oldListed || i < 0 || p.Agent != "" || team.Bindings(rows)[terminal] != "" {
		return herdr.PaneInfo{}, refused
	}
	r := tabsOf(teams[i])
	ws, _ := r.Workspace(l.Workspaces)
	labelled := slices.IndexFunc(l.Tabs, func(t herdr.TabInfo) bool {
		return t.WorkspaceID == ws && t.Label == row.LogicalID && t.TabID != p.TabID
	})
	inTab := slices.IndexFunc(l.Panes, func(q herdr.PaneInfo) bool { return q.TabID == p.TabID && q.PaneID != p.PaneID })
	agent := slices.IndexFunc(l.Agents, func(a herdr.AgentInfo) bool {
		return a.TerminalID == terminal || a.PaneID == p.PaneID || a.Name == row.LogicalID
	})
	if group, ok := r.Type(row.LogicalID); !ok || group != row.Group || p.WorkspaceID != ws || l.tabLabel(p.TabID) != row.LogicalID || labelled >= 0 || inTab >= 0 || agent >= 0 {
		return herdr.PaneInfo{}, refused
	}
	if _, replaced, err := replacementOf(pending, p.PaneID, terminal, func(t string) (bool, error) { _, ok := byTerminal(l.Panes, t); return ok, nil }); err != nil || replaced {
		return herdr.PaneInfo{}, guarded
	}
	now, err := s.Herdr.GetPane(ctx, p.PaneID)
	if errors.Is(err, herdr.ErrPaneNotFound) || (err == nil && (now.TerminalID != terminal || now.TabID != p.TabID || now.Agent != "")) {
		return herdr.PaneInfo{}, refused
	}
	if err != nil {
		return herdr.PaneInfo{}, herdrFailed("get "+p.PaneID, err)
	}
	info, err := s.Herdr.PaneProcessInfo(ctx, p.PaneID)
	fg := info.ForegroundProcesses
	if err != nil || info.ShellPID == 0 || info.ForegroundProcessGroupID != info.ShellPID || len(fg) != 1 || fg[0].PID != info.ShellPID || !shells[fg[0].Name] || len(fg[0].Argv) != 1 {
		return herdr.PaneInfo{}, refused
	}
	if s.HasChildren == nil {
		return herdr.PaneInfo{}, refused
	}
	if kids, err := s.HasChildren(int(info.ShellPID)); err != nil || kids {
		return herdr.PaneInfo{}, refused
	}
	for _, w := range rows {
		if w.ShellPID == info.ShellPID && s.sameShell(w) {
			return herdr.PaneInfo{}, refused
		}
	}
	return p, nil
}

// sameShell is true unless w's start time proves its pid's shell another.
func (s *Service) sameShell(w store.Worker) bool {
	if s.StartTime == nil {
		return true
	}
	start, err := s.StartTime(int(w.ShellPID))
	return err != nil || start == w.ShellStart
}
