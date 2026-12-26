package workforce

import (
	"cmp"
	"fmt"
	"time"

	"github.com/abanna/herdr-agentisan/internal/routing"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

var groupPurpose = map[string]string{
	"research":  "Investigate a question before a change",
	"coder":     "Implement, refactor and test changes",
	"precheck":  "Challenge a plan or check a change before review",
	"qa":        "Test the finished change independently",
	"review":    "Review changes with Codex",
	"librarian": "Keep documentation and tracking records current",
	"debugger":  "Investigate incidents with Claude",
}

// Advice never participates in a launch. Count the same seats as status,
// including a starter before herdr can detect its agent. A detected agent
// takes precedence over the provider recorded at launch.
func (s *Service) providerAdvice(groups []GroupStatus) string {
	var total, claude, codex int
	var choice bool
	for _, g := range groups {
		total += g.Occupied
		choice = choice || (g.Configured && g.Name != settings.ReviewType && g.Name != settings.DebuggerType)
		for _, m := range g.Members {
			switch cmp.Or(m.Agent, m.Provider) {
			case routing.Claude:
				claude++
			case routing.Codex:
				codex++
			}
		}
	}

	var weeks map[string]snapshot.Week
	if s.Weekly != nil {
		weeks = s.Weekly()
	}
	now := s.now()
	c, cLow, cFresh := weekLeft(weeks[routing.Claude], now)
	x, xLow, xFresh := weekLeft(weeks[routing.Codex], now)
	line := fmt.Sprintf("Workers — Claude %d, Codex %d, unknown %d. Weekly left — Claude %s, Codex %s. ",
		claude, codex, total-claude-codex, c, x)
	line += "Review runs on Codex only. The debugger runs on Claude only."
	if !choice {
		return line
	}
	line += " For other roles, choose with worker spawn --provider. "
	switch {
	case cLow && xLow:
		line += "Both limits are low. "
		if weeks[routing.Claude].Used < weeks[routing.Codex].Used {
			return line + "Suggest Claude next because it has more left."
		}
		if weeks[routing.Codex].Used < weeks[routing.Claude].Used {
			return line + "Suggest Codex next because it has more left."
		}
	case cLow:
		return line + "Suggest Codex next because Claude has 5% or less left."
	case xLow:
		return line + "Suggest Claude next because Codex has 5% or less left."
	case !cFresh || !xFresh:
		line += "Use counts only until both limits are current. "
	}
	switch {
	case claude < codex:
		return line + "Suggest Claude next because it has fewer workers."
	case codex < claude:
		return line + "Suggest Codex next because it has fewer workers."
	default:
		return line + "Counts are even. Use the target group's default_provider."
	}
}

// Usage only rises before reset, so a low reading holds even when stale (A88).
func weekLeft(w snapshot.Week, now time.Time) (reading string, low, fresh bool) {
	if !w.ValidAt(now) {
		return "unknown", false, false
	}
	age := now.Sub(w.ReportedAt) / time.Second
	if age >= 180 {
		return fmt.Sprintf("%d%% (stale, %ds ago)", 100-w.Used, age), w.Used >= 95, false
	}
	return fmt.Sprintf("%d%% (%ds ago)", 100-w.Used, age), w.Used >= 95, true
}
