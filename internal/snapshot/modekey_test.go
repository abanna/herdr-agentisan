package snapshot_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// TestBossModeRoundTrips (#280): the boss's mode is served again as sent, and
// a boss without one has no such key.
func TestBossModeRoundTrips(t *testing.T) {
	t.Parallel()
	for _, boss := range []string{
		`{"name":"boss","pane_id":"p","status":"idle","mode":"auto"}`,
		`{"name":"boss","pane_id":"p","status":"idle"}`,
	} {
		s, err := snapshot.Decode(strings.NewReader(`{"v":1,"at":"2026-10-09T17:19:00Z","team":"t","boss":` + boss + `,"groups":[]}`))
		require.NoError(t, err, boss)
		raw, err := json.Marshal(s.Boss)
		require.NoError(t, err)
		assert.JSONEq(t, boss, string(raw))
	}
}

// TestDecodeRefusesAModeOnAWorker (#280): the boss alone has a mode.
func TestDecodeRefusesAModeOnAWorker(t *testing.T) {
	t.Parallel()
	_, err := snapshot.Decode(strings.NewReader(`{"v":1,"at":"2026-10-09T17:19:00Z","team":"t","groups":[{"name":"g","agents":[{"name":"a","status":"idle","mode":"auto"}]}]}`))
	require.ErrorIs(t, err, snapshot.ErrInvalid)
	assert.ErrorContains(t, err, `unknown key "mode"`)
}
