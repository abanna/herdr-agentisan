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

func TestPaneUsageWindows(t *testing.T) {
	t.Parallel()
	five := &snapshot.Limit{Used: 23, ResetsAt: time.Unix(1738425600, 0).UTC()}
	seven := &snapshot.Limit{Used: 41, ResetsAt: time.Unix(1738857600, 0).UTC()}
	for name, tc := range map[string]struct {
		token       string
		five, seven *snapshot.Limit
	}{
		"both":              {"23@1738425600 41@1738857600", five, seven},
		"only five":         {"23@1738425600 -", five, nil},
		"only seven":        {"- 41@1738857600", nil, seven},
		"bad second window": {"23@1738425600 101@1", five, nil},
		"last reset":        {"23@253402300799 41@1738857600", &snapshot.Limit{Used: 23, ResetsAt: time.Unix(253402300799, 0).UTC()}, seven},
		"milliseconds":      {"23@1798000000000 41@1738857600", nil, seven},
		"past year 9999":    {"23@253402300800 41@1738857600", nil, seven},
		"overflow":          {"23@9223372036854775808 41@1738857600", nil, seven},
		"negative":          {"-1@1 41@1738857600", nil, seven},
		"invalid bytes":     {"\xff 41@1738857600", nil, seven},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tokens := reported("claude-opus-5-5", modelAt)
			tokens["usage"] = tc.token
			_, panes := modelPanes(inTeam(pane("wJ:p1", "", "claude", "working", tokens), "boss"))
			u := panes["wJ:p1"].Usage
			require.NotNil(t, u)
			assert.Equal(t, tc.five, u.FiveHour)
			assert.Equal(t, tc.seven, u.SevenDay)
		})
	}
}

func TestNoUsageTokenStopsTheSnapshot(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"- 41@1", "99@1798000000000 41@1", "high on 99@1 41@1", "\xff 41@1"} {
		tokens := reported("claude-opus-5-5", modelAt)
		tokens["usage"], tokens["mode"] = token, "auto@1738425600000"
		m, _ := modelPanes(inTeam(pane("wJ:p1", "", "claude", "working", tokens), "boss"))
		raw, err := json.Marshal(team.Snapshot(m, liveProject, modelAt, nil, nil))
		require.NoError(t, err)
		s, err := snapshot.Decode(bytes.NewReader(raw))
		require.NoError(t, err)
		require.NotNil(t, s.Boss)
		assert.NotContains(t, string(raw), `"usage":`)
		assert.NotContains(t, string(raw), `"mode":`)
	}
}

func TestUsageNeedsExactlyTwoWords(t *testing.T) {
	t.Parallel()
	for _, token := range []string{"", "23@1", " 23@1", "23@1 ", "23@1  41@2", "23@1 - -", "high off 23@1 41@2"} {
		tokens := reported("claude-opus-5-5", modelAt)
		tokens["usage"] = token
		_, panes := modelPanes(inTeam(pane("wJ:p1", "", "claude", "working", tokens), "boss"))
		assert.Nil(t, panes["wJ:p1"].Usage, token)
	}
}

func TestGateCtxDropsAnEarlierAgentsUsage(t *testing.T) {
	t.Parallel()
	tokens := reported("claude-opus-5-5", modelAt)
	tokens["usage"] = "23@1 -"
	m, _ := modelPanes(inTeam(pane("wJ:p1", "", "claude", "working", tokens), "boss"))
	require.Len(t, m.Projects, 1)
	boss := m.Projects[0].Boss
	require.Len(t, boss, 1)
	team.GateCtx(&m, map[string]time.Time{"wJ:p1": modelAt})
	require.NotNil(t, boss[0].Pane.Usage)
	team.GateCtx(&m, map[string]time.Time{"wJ:p1": modelAt.Add(time.Millisecond)})
	assert.Nil(t, boss[0].Pane.Usage)
}

func TestUsageNeedsAModel(t *testing.T) {
	t.Parallel()
	_, panes := modelPanes(inTeam(pane("wJ:p1", "", "claude", "working", map[string]string{"usage": "23@1 -"}), "boss"))
	assert.Nil(t, panes["wJ:p1"].Usage)
}
