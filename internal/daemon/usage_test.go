package daemon_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// TestTeamPollServesTheBossUsage (#280): the usage token on the boss's pane
// comes out of the snapshot op, read back with the dashboard's own strict
// decode, which refuses a key its list does not hold.
func TestTeamPollServesTheBossUsage(t *testing.T) {
	t.Parallel()
	servesBossUsage(t, "high on 23@1738425600 -", `{"effort":"high","fast":true,"five_hour":{"used":23,"resets_at":"2025-02-01T16:00:00Z"}}`)
}

// TestTeamPollServesPastABadReset (#280): a reset time in milliseconds
// already on the boss's pane costs its own window, not the team's snapshot.
func TestTeamPollServesPastABadReset(t *testing.T) {
	t.Parallel()
	servesBossUsage(t, "high on 23@1798000000000 41@1738857600", `{"effort":"high","fast":true,"seven_day":{"used":41,"resets_at":"2025-02-06T16:00:00Z"}}`)
}

// servesBossUsage polls a team whose boss's pane has the usage token and
// waits for a snapshot whose boss has the usage want.
func servesBossUsage(t *testing.T, token, want string) {
	t.Helper()
	th := newTeamHerdr(t)
	th.setAgents(named("wJ:p1", liveShort+"-boss"))
	th.setPane("wJ:p1", "agent", "claude")
	th.setToken("wJ:p1", "model", "claude-opus-5-5")
	th.setToken("wJ:p1", "model_at", "4000000000000")
	th.setToken("wJ:p1", "usage", token)
	var logs lockedLog
	dir := shortDir(t)
	o := teamOpts(t, dir, th, noticesConfig(t, "gap = 0\n"))
	ctxRun(t, o, &logs)
	waitLine(t, &logs, "the daemon started")
	served(t, socketPath(t, dir, th.path), func(s snapshot.Snapshot) bool {
		raw, err := json.Marshal(s.Boss)
		require.NoError(t, err)
		var boss struct {
			Usage json.RawMessage `json:"usage"`
		}
		require.NoError(t, json.Unmarshal(raw, &boss))
		return string(boss.Usage) == want
	})
}
