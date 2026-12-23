package team_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// bossUsage is the usage the snapshot's boss carries, as JSON, "" for none,
// when its pane has the usage token beside a model reported at modelAt and
// its agent started at start.
func bossUsage(t *testing.T, usage string, start time.Time) string {
	t.Helper()
	tokens := reported("claude-opus-5-5", modelAt)
	tokens["usage"] = usage
	m, _ := modelPanes(inTeam(pane("wJ:p1", "", "claude", "working", tokens), "boss"))
	team.GateCtx(&m, map[string]time.Time{"wJ:p1": start})
	s := team.Snapshot(m, liveProject, modelAt, nil, nil)
	require.NotNil(t, s.Boss)
	raw, err := json.Marshal(s.Boss)
	require.NoError(t, err)
	var boss struct {
		Usage json.RawMessage `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(raw, &boss))
	return string(boss.Usage)
}

// TestSnapshotBossUsage (#280): the boss carries its usage token's four
// words, each left out when it is "-" or not what the report writes, and no
// usage when the token is not one the report writes.
func TestSnapshotBossUsage(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ token, want string }{
		"all of them": {
			"high off 23@1738425600 41@1738857600",
			`{"effort":"high","fast":false,"five_hour":{"used":23,"resets_at":"2025-02-01T16:00:00Z"},"seven_day":{"used":41,"resets_at":"2025-02-06T16:00:00Z"}}`,
		},
		"fast mode alone": {"- on - -", `{"fast":true}`},
		"bad words":       {"low maybe 101@1738425600 5@x", `{"effort":"low"}`},
		"more bad words":  {"low - -1@1738425600 5", `{"effort":"low"}`},
		"no token":        {"", ""},
		"too few words":   {"high off", ""},
		"too many words":  {"high off - - -", ""},
		"a double space":  {"high  off - -", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := bossUsage(t, tc.token, time.Time{})
			if tc.want == "" {
				assert.Empty(t, got)
				return
			}
			assert.JSONEq(t, tc.want, got)
		})
	}
}

// TestNoUsageTokenStopsTheSnapshot (#280): whatever usage token is on the
// boss's pane, an older build's or another program's, the team's snapshot
// encodes and passes the dashboard's strict decode, and a value it cannot
// carry is left out alone.
func TestNoUsageTokenStopsTheSnapshot(t *testing.T) {
	t.Parallel()
	const rest = `"seven_day":{"used":41,"resets_at":"2025-02-06T16:00:00Z"}`
	for words, want := range map[string]string{
		"high on 23@1798000000000":        `{"effort":"high","fast":true,` + rest + `}`, // milliseconds
		"high on 23@253402300799":         `{"effort":"high","fast":true,"five_hour":{"used":23,"resets_at":"9999-12-31T23:59:59Z"},` + rest + `}`,
		"high on 23@253402300800":         `{"effort":"high","fast":true,` + rest + `}`,
		"high on 23@9223372036854775807":  `{"effort":"high","fast":true,` + rest + `}`,
		"high on 23@-9223372036854775808": `{"effort":"high","fast":true,` + rest + `}`,
		"high on 101@1738425600":          `{"effort":"high","fast":true,` + rest + `}`,
		"high on NaN@1738425600":          `{"effort":"high","fast":true,` + rest + `}`,
		"hi\x00gh on -":                   `{"fast":true,` + rest + `}`,
		"hi\xffgh on -":                   `{"fast":true,` + rest + `}`,
		`<"\> 1 -`:                        `{"effort":"<\"\\>",` + rest + `}`,
	} {
		t.Run(words, func(t *testing.T) {
			t.Parallel()
			tokens := reported("claude-opus-5-5", modelAt)
			tokens["usage"] = words + " 41@1738857600"
			m, _ := modelPanes(inTeam(pane("wJ:p1", "", "claude", "working", tokens), "boss"))
			raw, err := json.Marshal(team.Snapshot(m, liveProject, modelAt, nil, nil))
			require.NoError(t, err)
			s, err := snapshot.Decode(bytes.NewReader(raw))
			require.NoError(t, err)
			require.NotNil(t, s.Boss)
			got, err := json.Marshal(s.Boss.Usage)
			require.NoError(t, err)
			assert.JSONEq(t, want, string(got))
		})
	}
}

// TestGateCtxDropsAnEarlierAgentsUsage (#280): a usage reported before the
// pane's agent started is one an agent before it left, as its model is.
func TestGateCtxDropsAnEarlierAgentsUsage(t *testing.T) {
	t.Parallel()
	assert.JSONEq(t, `{"effort":"high"}`, bossUsage(t, "high - - -", modelAt), "reported as the agent started")
	assert.Empty(t, bossUsage(t, "high - - -", modelAt.Add(time.Millisecond)), "reported before it")
}

// TestUsageNeedsAModel (#280): model_at dates a usage, so one beside no model
// is not read.
func TestUsageNeedsAModel(t *testing.T) {
	t.Parallel()
	m, _ := modelPanes(inTeam(pane("wJ:p1", "", "claude", "working", map[string]string{"usage": "high - - -"}), "boss"))
	s := team.Snapshot(m, liveProject, modelAt, nil, nil)
	require.NotNil(t, s.Boss)
	assert.Nil(t, s.Boss.Usage)
}
