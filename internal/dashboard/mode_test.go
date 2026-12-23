package dashboard_test

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// TestUsageLineShowsTheMode (#280): the boss's permission mode stands between
// the effort and fast mode, also when nothing else is reported.
func TestUsageLineShowsTheMode(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/full.json")
	require.NoError(t, err)
	for keys, want := range map[string]string{
		`"mode": "auto", "usage": ` + allUsage: "effort high · mode auto · fast off · 5h 23% →18:00 · 7d 41% →Fri 09:00",
		`"mode": "bypassPermissions"`:          "effort – · mode bypassPermissions · fast – · 5h – · 7d –",
	} {
		s, err := snapshot.Decode(strings.NewReader(strings.Replace(string(raw), `"boss": {`, `"boss": {`+keys+`, `, 1)))
		require.NoError(t, err)
		got := usageFrame(&s, 80, 24)[3]
		assert.Equal(t, "│ "+want, strings.TrimRight(strings.TrimSuffix(got, "│"), " "))
	}
}
