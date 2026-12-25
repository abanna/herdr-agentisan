package snapshot_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

func TestWeeklySnapshotV1(t *testing.T) {
	t.Parallel()
	const week = `{"used":0,"reported_at":"2026-10-09T17:19:00Z","resets_at":"2026-10-16T17:19:00Z"}`
	doc := func(extra string) string {
		return `{"v":1,"at":"2026-10-09T17:19:00Z","team":"t","groups":[]` + extra + `}`
	}
	for _, extra := range []string{"", `,"weekly":{}`, `,"weekly":{"claude":` + week + `}`, `,"weekly":{"claude":` + week + `,"codex":` + week + `}`} {
		s, err := snapshot.Decode(strings.NewReader(doc(extra)))
		require.NoError(t, err)
		raw, err := json.Marshal(s)
		require.NoError(t, err)
		require.JSONEq(t, doc(extra), string(raw))
	}
	for _, bad := range []string{
		`,"weekly":{"Codex":{}}`, `,"weekly":{"other":{}}`, `,"weekly":null`, `,"weekly":{"claude":null}`,
		`,"weekly":{"codex":` + week + `,"codex":` + week + `}`, `,"boss":{"name":"b","status":"idle","weekly":{}}`,
	} {
		_, err := snapshot.Decode(strings.NewReader(doc(bad)))
		require.ErrorIs(t, err, snapshot.ErrInvalid, bad)
	}
	for _, bad := range []string{
		strings.Replace(week, `"reported_at":"2026-10-09T17:19:00Z",`, "", 1),
		strings.Replace(week, `"2026-10-16T17:19:00Z"`, "null", 1),
		"{}", strings.Replace(week, `"used":0,`, "", 1),
		strings.Replace(week, "0,", "null,", 1), strings.Replace(week, "0,", "101,", 1), strings.Replace(week, "0,", "-1,", 1),
		strings.Replace(week, "17:19", "17:20", 1), strings.Replace(week, "10-16", "10-09", 1),
		strings.Replace(week, "10-16", "10-17", 1), strings.Replace(week, "reported_at", "Reported_at", 1),
	} {
		_, err := snapshot.Decode(strings.NewReader(doc(`,"weekly":{"codex":` + bad + `}`)))
		require.ErrorIs(t, err, snapshot.ErrInvalid, bad)
	}
}
