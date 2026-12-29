package workforce

import (
	"context"
	"fmt"
	"slices"
	"strconv"

	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// unnamedPane stands for the boss's pane in the rename: the warning never
// guesses which pane is the boss's.
const unnamedPane = "<the boss's pane>"

// bossUnnamed is the one warning for a team whose boss nothing reaches
// (ADR-001 A74, #216): agents run in its boss place and the daemon's
// delivery holds every message to it. It is nil while the daemon posts to
// the board; on a held board team once a pane bearing the boss's name shows
// an agent, as the daemon's remember needs; typed, once a pane bears the
// name; and when the place runs no agent. A held boss that bears its name
// waits for its agent: no rename is advised. The rename names no pane: nothing the
// daemon holds tells the boss's from a worker's left there, and the rename
// would hand that worker the boss's mail. It never fails its command: a
// count it cannot read is said as unknown. A live worker's pane that alone
// bears the name is warned of on the board too, with no count (#264).
// So is a pane the poll could not prove free of one (#370).
func (s *Service) bossUnnamed(ctx context.Context, t settings.Team, pr team.Project) []string {
	boss, delivery := tabsOf(t).BossTab(), notice.DeliverTyped
	if s.Delivery != nil {
		delivery = s.Delivery(t.Project)
	}
	seen := notice.BossAgent(&team.Model{Projects: []team.Project{pr}}, t.Project, boss) != ""
	if i := slices.IndexFunc(pr.Boss, func(w team.Worker) bool { return w.Bound && w.Pane.Name == boss }); i >= 0 && delivery == notice.DeliverBoard && !seen {
		return []string{fmt.Sprintf("%s is on pane %s, which belongs to the live worker %s, so board commands there are refused for the boss. The boss's messages are posted on the board. Remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name.", boss, pr.Boss[i].Pane.ID, pr.Boss[i].ID)}
	}
	maybe := slices.IndexFunc(pr.Boss, func(w team.Worker) bool {
		return !w.Bound && w.Pane.Name == boss && s.MaybeWorker != nil && s.MaybeWorker(w.Pane.ID)
	})
	if maybe < 0 && (delivery == notice.DeliverBoard || delivery == notice.DeliverHeld && seen) {
		return nil
	}
	held := func() string {
		p, err := s.Store.BoardPending(ctx, t.Project, boss, notice.CeilingMark)
		switch {
		case err != nil:
			return "an unknown number of messages wait"
		case p.Held == 1:
			return "1 message waits"
		}
		return strconv.Itoa(p.Held) + " messages wait"
	}
	if maybe >= 0 {
		what := "nothing reaches the boss: " + held()
		if delivery == notice.DeliverBoard {
			what = "board commands there are refused for the boss. The boss's messages are posted on the board"
		}
		return []string{fmt.Sprintf("%s is on pane %s, which may still belong to a live worker, so %s. If this lasts, remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name.", boss, pr.Boss[maybe].Pane.ID, what)}
	}
	agents := false
	for _, w := range pr.Boss {
		if w.Bound && w.Pane.Name == boss { // held for a boss in a live worker's pane too (#264)
			return []string{fmt.Sprintf("%s is on pane %s, which belongs to the live worker %s, so nothing reaches the boss: %s. Remove the name from the old pane first. Start the boss in its own pane in the boss's tab and give it the name.", boss, w.Pane.ID, w.ID, held())}
		}
		if w.Pane.Name == boss {
			if delivery == notice.DeliverTyped {
				return nil
			}
			return []string{fmt.Sprintf("%s is named on pane %s, but herdr detects no agent there, so nothing reaches it: %s until its agent is seen.", boss, w.Pane.ID, held())}
		}
		if w.Pane.IsAgent() && !w.Bound {
			agents = true
		}
	}
	if !agents {
		return nil
	}
	return []string{fmt.Sprintf("%s has no agent name, so nothing reaches it: %s for it. Run: herdr agent rename %s %s", boss, held(), unnamedPane, boss)}
}

// typedAtForm is the one warning of up and spawn for a boss whose typed mail
// can answer its open question form, as team check judges it (#361).
func (s *Service) typedAtForm(t settings.Team) []string {
	boss, _, _, atForm := s.bossRoute(t)
	if !atForm {
		return nil
	}
	return []string{fmt.Sprintf("a message typed to %s can answer its open question form. Run herdr-agentisan team check --project %s", boss, t.Project)}
}
