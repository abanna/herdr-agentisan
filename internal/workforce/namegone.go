package workforce

import (
	"fmt"
	"regexp"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// Keep both command arguments shell-safe and the full command within notice.MaxLine.
var commandPane = regexp.MustCompile(`^w[[:alnum:]]+:p[[:alnum:]]+$`)

type missingName struct {
	id, terminal, pane string
	generation         int64
	mismatch           bool
}

// NameWatch remembers unnamed workers from the last successful team poll.
type NameWatch struct{ last map[missingName]bool }

// Observe tells a boss once while the same binding stays eligible.
// Call only on successful reads. A terminal proves only the binding.
// The operator still has to identify the current session before any rename.
func (n *NameWatch) Observe(m team.Model, rows []store.Worker, agents []herdr.AgentInfo) []notice.Notice {
	bound := map[string]store.Worker{}
	for _, r := range rows {
		if r.Status == store.StatusActive && !r.HandoffPending {
			bound[r.LogicalID] = r
		}
	}
	now := map[missingName]bool{}
	var out []notice.Notice
	for _, p := range m.Projects {
		for _, g := range p.Groups {
			for _, w := range g.Workers {
				r := bound[w.ID]
				if !w.Bound || r.Project != p.Name || m.MaybeWorker[w.Pane.ID] {
					continue
				}
				// Two known agents tell a mismatch. With one unknown the last answer stands.
				known := r.Provider != "" && w.Pane.Agent != ""
				key := missingName{w.ID, r.TerminalID, w.Pane.ID, r.Generation, true}
				key.mismatch = known && r.Provider != w.Pane.Agent || !known && n.last[key]
				if !key.eligible(agents) {
					continue
				}
				now[key] = true
				if !n.last[key] {
					text := fmt.Sprintf("Mail for %s waits. The session has no name. First inspect the pane with herdr pane read %s --source visible (read only).", w.ID, w.Pane.ID)
					if key.mismatch {
						text += " The running agent differs from the recorded one. Do not rename it. It would get " + w.ID + "'s mail."
					} else {
						text += fmt.Sprintf(" Do not rename another session. It would get %[1]s's mail. Only if you verify the session belongs to %[1]s and no other agent has that name, run herdr agent rename %[2]s %[1]s", w.ID, w.Pane.ID)
					}
					out = append(out, notice.Notice{Project: r.Project, Subject: w.Pane.ID, Worker: w.ID, Kind: notice.NameMissing, Text: text})
				}
			}
		}
	}
	n.last = now
	return out
}

func (k missingName) eligible(agents []herdr.AgentInfo) bool {
	seen := false
	for _, a := range agents {
		if a.Name == k.id {
			return false
		}
		if a.PaneID == k.pane || a.TerminalID == k.terminal {
			if seen || a.Name != "" || a.PaneID != k.pane || a.TerminalID != k.terminal {
				return false
			}
			seen = true
		}
	}
	return seen && safeWorkerName(k.id) && len(k.pane) <= 32 && commandPane.MatchString(k.pane)
}
