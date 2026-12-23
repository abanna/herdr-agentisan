package snapshot_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// usageDoc is a snapshot whose boss carries usage (#280).
func usageDoc(usage string) string {
	return `{"v":1,"at":"2026-10-09T17:19:00Z","team":"t","boss":{"name":"boss","pane_id":"p","status":"idle","usage":` + usage + `},"groups":[]}`
}

// TestBossUsageRoundTrips (#280): every usage key is optional, and one that
// is sent is served again as it was, fast mode off included.
func TestBossUsageRoundTrips(t *testing.T) {
	t.Parallel()
	for _, usage := range []string{
		`{}`,
		`{"effort":"high","fast":false}`,
		`{"five_hour":{"used":0,"resets_at":"2026-10-09T18:00:00Z"},"seven_day":{"used":100,"resets_at":"2026-10-16T09:00:00Z"}}`,
	} {
		s, err := snapshot.Decode(strings.NewReader(usageDoc(usage)))
		require.NoError(t, err, usage)
		raw, err := json.Marshal(s.Boss)
		require.NoError(t, err)
		assert.JSONEq(t, `{"name":"boss","pane_id":"p","status":"idle","usage":`+usage+`}`, string(raw))
	}
}

// TestDecodeRefusesBadUsage (#280): a limit outside 0..100, one that lacks a
// key, a time that is not RFC 3339, an unknown key, and a usage on a worker.
func TestDecodeRefusesBadUsage(t *testing.T) {
	t.Parallel()
	limit := func(body string) string { return usageDoc(`{"seven_day":{` + body + `}}`) }
	for name, tc := range map[string]struct{ doc, says string }{
		"below 0":       {limit(`"used":-1,"resets_at":"2026-10-09T18:00:00Z"`), "rate limit"},
		"above 100":     {limit(`"used":101,"resets_at":"2026-10-09T18:00:00Z"`), "rate limit"},
		"no reset time": {limit(`"used":5`), `"resets_at" is required`},
		"no use":        {limit(`"resets_at":"2026-10-09T18:00:00Z"`), `"used" is required`},
		"a Unix time":   {limit(`"used":5,"resets_at":1738425600`), "RFC 3339"},
		"unknown key":   {usageDoc(`{"spend":1}`), `unknown key "spend"`},
		"on a worker":   {`{"v":1,"at":"2026-10-09T17:19:00Z","team":"t","groups":[{"name":"g","agents":[{"name":"a","status":"idle","usage":{}}]}]}`, `unknown key "usage"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := snapshot.Decode(strings.NewReader(tc.doc))
			require.ErrorIs(t, err, snapshot.ErrInvalid)
			assert.ErrorContains(t, err, tc.says)
		})
	}
}
