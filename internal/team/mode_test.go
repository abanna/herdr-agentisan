package team_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/report"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
	"github.com/abanna/herdr-agentisan/internal/team"
)

// bossMode is the mode the snapshot's boss carries when agent runs in its
// pane, started at start, under the mode token. The snapshot must pass the
// dashboard's strict decode.
func bossMode(t *testing.T, agent, token string, start time.Time) string {
	t.Helper()
	m, _ := modelPanes(inTeam(pane("wJ:p1", "", agent, "working", map[string]string{"mode": token}), "boss"))
	team.GateCtx(&m, map[string]time.Time{"wJ:p1": start})
	raw, err := json.Marshal(team.Snapshot(m, liveProject, modelAt, nil, nil))
	require.NoError(t, err)
	_, err = snapshot.Decode(bytes.NewReader(raw))
	require.NoError(t, err)
	var s struct {
		Boss *struct {
			Mode string `json:"mode"`
		} `json:"boss"`
	}
	require.NoError(t, json.Unmarshal(raw, &s))
	require.NotNil(t, s.Boss)
	return s.Boss.Mode
}

// TestSnapshotBossMode (#280): the boss carries its mode token's mode, and
// none when the token is not one the report writes.
func TestSnapshotBossMode(t *testing.T) {
	t.Parallel()
	at := "@" + report.FormatModelAt(modelAt)
	for token, want := range map[string]string{
		"auto" + at:              "auto",
		"bypassPermissions" + at: "bypassPermissions",
		"":                       "",
		"auto":                   "",
		"auto@":                  "",
		"auto@soon":              "",
		"auto@-5":                "",
		at:                       "",
		"accept edits" + at:      "",
		"au\x00to" + at:          "",
		"au\xffto" + at:          "",
		"auto@1" + at:            "",
	} {
		t.Run(token, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, want, bossMode(t, "claude", token, time.Time{}))
		})
	}
}

// TestGateCtxDropsAnEarlierAgentsMode (#280): a mode reported before the
// pane's agent started is one an agent before it left.
func TestGateCtxDropsAnEarlierAgentsMode(t *testing.T) {
	t.Parallel()
	token := "plan@" + report.FormatModelAt(modelAt)
	assert.Equal(t, "plan", bossMode(t, "claude", token, modelAt), "reported as the agent started")
	assert.Empty(t, bossMode(t, "claude", token, modelAt.Add(time.Millisecond)), "reported before it")
}

// TestSnapshotNeverShowsACodexsMode (#280): a mode token counts only where
// herdr detects claude, whether or not the agent's start is known: a Codex
// hook that lost its parents, or a Claude before the Codex, may have left it.
func TestSnapshotNeverShowsACodexsMode(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]time.Time{"start unknown": {}, "started before the report": modelAt.Add(-time.Second)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assert.Empty(t, bossMode(t, "codex", "auto@"+report.FormatModelAt(modelAt), start))
		})
	}
}
