package workforce_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/notice"
	"github.com/abanna/herdr-agentisan/internal/store"
	"github.com/abanna/herdr-agentisan/internal/team"
	"github.com/abanna/herdr-agentisan/internal/workforce"
)

func TestNameWatchNeedsAnUnambiguousSeat(t *testing.T) {
	t.Parallel()
	const id = "ha-coder-1"
	row := store.Worker{Project: "ha", LogicalID: id, Status: store.StatusActive, TerminalID: "term"}
	seat := team.Worker{ID: id, Bound: true, Pane: team.Pane{ID: "w14:p2", TerminalID: "term"}}
	a := herdr.AgentInfo{PaneID: "w14:p2", TerminalID: "term"}
	var watch workforce.NameWatch
	uncertain := map[string]bool{}
	count := func(r store.Worker, w team.Worker, agents ...herdr.AgentInfo) int {
		group := team.Group{Workers: []team.Worker{w}}
		m := team.Model{Projects: []team.Project{{Name: "ha", Groups: []team.Group{group}}}}
		m.MaybeWorker = uncertain
		return len(watch.Observe(m, []store.Worker{r}, agents))
	}
	uncertain[a.PaneID] = true
	require.Zero(t, count(row, seat, a))
	uncertain[a.PaneID] = false
	for _, bad := range []herdr.AgentInfo{
		{PaneID: a.PaneID, TerminalID: "new"},
		{PaneID: "w14:p3", TerminalID: "term"},
		{PaneID: a.PaneID, TerminalID: "term", Name: "other"},
	} {
		require.Zero(t, count(row, seat, bad))
		require.Zero(t, count(row, seat, a, bad))
	}
	require.Zero(t, count(row, seat, a, herdr.AgentInfo{Name: id}))
	require.Zero(t, count(row, seat, a, a))
	require.Zero(t, count(row, seat))
	unbound := seat
	unbound.Bound = false
	require.Zero(t, count(row, unbound, a))
	other := row
	other.HandoffPending = true
	require.Zero(t, count(other, seat, a))
	other = row
	other.Project = "other"
	require.Zero(t, count(other, seat, a))
	other = row
	other.Status = store.StatusStarting
	require.Zero(t, count(other, seat, a))
	other = row
	other.TerminalID = "new"
	require.Zero(t, count(other, seat, a))
	// Names that would change the command or make it too long to fit a notice.
	for _, suffix := range []string{";exit", " ", "\n", "\r\n", "\x00", "\xff", "\xfe", "\xef\xbb\xbf", "é", "e\u0301", "\xe2\x82", "$(id)"} {
		badSeat, badAgent := seat, a
		badSeat.Pane.ID += suffix
		badAgent.PaneID = badSeat.Pane.ID
		require.Zero(t, count(row, badSeat, badAgent), "%q", suffix)
		other, badSeat = row, seat
		other.LogicalID += suffix
		badSeat.ID = other.LogicalID
		require.Zero(t, count(other, badSeat, a), "%q", suffix)
	}
	for _, tc := range []struct{ workerLen, paneLen, want int }{
		{32, 33, 0}, {33, 32, 0}, {32, 32, 1},
	} {
		w, r, agent := seat, row, a
		r.LogicalID = "ha-" + strings.Repeat("x", tc.workerLen-5) + "-1"
		w.ID = r.LogicalID
		agent.PaneID = "w1:p" + strings.Repeat("1", tc.paneLen-4)
		w.Pane.ID = agent.PaneID
		require.Equal(t, tc.want, count(r, w, agent))
	}
	require.Equal(t, 1, count(row, seat, a))
	require.Zero(t, count(row, seat, a))
	row.Generation++
	require.Equal(t, 1, count(row, seat, a))
	require.Zero(t, count(row, seat, herdr.AgentInfo{PaneID: a.PaneID, TerminalID: a.TerminalID, Name: id}))
	require.Equal(t, 1, count(row, seat, a))
}

func TestNameWatchChecksProviderBeforeSuggestingRename(t *testing.T) {
	t.Parallel()
	id, pane := "ha-"+strings.Repeat("x", 27)+"-1", "w1:p"+strings.Repeat("1", 28)
	row := store.Worker{LogicalID: id, Project: "ha", TerminalID: "term", Status: store.StatusActive, Provider: "claude"}
	agent := herdr.AgentInfo{PaneID: pane, TerminalID: row.TerminalID}
	var watch workforce.NameWatch
	for i, tc := range []struct {
		recorded, running string
		told              int
	}{
		{"", "codex", 1}, // nothing recorded to differ from
		{"claude", "claude", 0},
		{"claude", "codex", 1},
		{"claude", "", 0}, // unknown keeps the last answer: no rename line for a known stranger
		{"claude", "codex", 0},
		{"", "codex", 0},
		{"claude", "claude", 1},
		{"claude", "", 0},
	} {
		row.Provider = tc.recorded
		seat := team.Worker{Bound: true, ID: id, Pane: team.Pane{ID: pane, TerminalID: row.TerminalID, Agent: tc.running}}
		g := team.Group{Workers: []team.Worker{seat}}
		m := team.Model{Projects: []team.Project{{Name: row.Project, Groups: []team.Group{g}}}}
		ns := watch.Observe(m, []store.Worker{row}, []herdr.AgentInfo{agent})
		require.Len(t, ns, tc.told, "step %d", i)
		if tc.told == 0 {
			continue
		}
		n := ns[0]
		require.Equal(t, notice.NameMissing, n.Kind)
		require.Equal(t, id, n.Worker)
		require.Equal(t, pane, n.Subject)
		require.Equal(t, row.Project, n.Project)
		require.LessOrEqual(t, len(n.Text), notice.MaxLine)
		require.Contains(t, n.Text, "herdr pane read "+pane+" --source visible")
		if tc.recorded != "" && tc.running != tc.recorded {
			require.Contains(t, n.Text, "differs")
			require.NotContains(t, n.Text, "herdr agent rename")
		} else {
			require.Contains(t, n.Text, "herdr agent rename "+pane+" "+id)
		}
	}
}
