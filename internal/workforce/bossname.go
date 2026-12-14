package workforce

import (
	"context"
	"fmt"
	"strconv"

	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/settings"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// unnamedPane stands for the boss's pane when its place runs several
// agents: the warning never guesses which one is the boss.
const unnamedPane = "<the boss's pane>"

// bossUnnamed is the one warning for a team whose boss nothing reaches
// (ADR-001 A74, #216): agents run in its boss place and the daemon's
// delivery holds every message to it. It is nil while the daemon posts to
// the board; on a held board team once a pane bearing the boss's name shows
// an agent, as the daemon's remember needs; typed, once a pane bears the
// name; and when the place runs no agent. A held boss that bears its name
// waits for its agent: no rename is advised. It never fails its command: a
// count it cannot read is said as unknown.
func (s *Service) bossUnnamed(ctx context.Context, t settings.Team, pr team.Project) []string {
	boss, delivery := tabsOf(t).BossTab(), notice.DeliverTyped
	if s.Delivery != nil {
		delivery = s.Delivery(t.Project)
	}
	seen := notice.BossAgent(&team.Model{Projects: []team.Project{pr}}, t.Project, boss) != ""
	if delivery == notice.DeliverBoard || delivery == notice.DeliverHeld && seen {
		return nil
	}
	held := func() string {
		if p, err := s.Store.BoardPending(ctx, t.Project, boss, notice.CeilingMark); err == nil {
			return strconv.Itoa(p.Held)
		}
		return "an unknown number of"
	}
	var agents []string
	for _, w := range pr.Boss {
		if w.Pane.Name == boss {
			if delivery == notice.DeliverTyped {
				return nil
			}
			return []string{fmt.Sprintf("%s is named on pane %s, but herdr detects no agent there, so nothing reaches it: %s messages wait until its agent is seen.", boss, w.Pane.ID, held())}
		}
		if w.Pane.IsAgent() {
			agents = append(agents, w.Pane.ID)
		}
	}
	if len(agents) == 0 {
		return nil
	}
	pane := unnamedPane
	if len(agents) == 1 {
		pane = agents[0]
	}
	return []string{fmt.Sprintf("%s has no agent name, so nothing reaches it: %s messages wait for it. Run: herdr agent rename %s %s", boss, held(), pane, boss)}
}
