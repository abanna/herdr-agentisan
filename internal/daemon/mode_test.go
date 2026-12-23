package daemon_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// TestTeamPollServesTheBossMode (#280): the mode token on the boss's pane
// comes out of the snapshot op, past the dashboard's own strict decode.
func TestTeamPollServesTheBossMode(t *testing.T) {
	t.Parallel()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", liveShort+"-boss"))
	th.setPane("wJ:p1", "agent", "claude")
	th.setToken("wJ:p1", "mode", "auto@4000000000000")
	var logs lockedLog
	dir := shortDir(t)
	ctxRun(t, teamOpts(t, dir, th, noticesConfig(t, "gap = 0\n")), &logs)
	waitLine(t, &logs, "the daemon started")
	served(t, socketPath(t, dir, th.path), func(s snapshot.Snapshot) bool {
		raw, err := json.Marshal(s.Boss)
		require.NoError(t, err)
		var boss struct {
			Mode string `json:"mode"`
		}
		require.NoError(t, json.Unmarshal(raw, &boss))
		return boss.Mode == "auto"
	})
}
