package snapshot_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

func TestDecodeRefusesRetiredBossKeys(t *testing.T) {
	t.Parallel()
	for key, value := range map[string]string{"mode": `"auto"`, "usage": `{}`} {
		for _, row := range []string{`"boss":%s,"groups":[]`, `"groups":[{"name":"g","agents":[%s]}]`} {
			agent := `{"name":"boss","pane_id":"p","status":"idle","` + key + `":` + value + `}`
			doc := `{"v":1,"at":"2026-10-09T17:19:00Z","team":"t",` + strings.Replace(row, "%s", agent, 1) + `}`
			_, err := snapshot.Decode(strings.NewReader(doc))
			require.ErrorIs(t, err, snapshot.ErrInvalid)
			assert.ErrorContains(t, err, `unknown key "`+key+`"`)
		}
	}
}
