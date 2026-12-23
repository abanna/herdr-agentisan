package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMessageNewIDRoundTripAndInvalidIDs(t *testing.T) {
	t.Parallel()
	e := newDaemonEnvWith(t, paneHerdr("w14:p1"))
	lookup := e.lookup(map[string]string{"HERDR_PANE_ID": "w14:p1"})
	mint := func() string {
		out, _, err := runOut(t, lookup, "message", "new-id")
		require.NoError(t, err)
		oneJSONObject(t, out)
		var result struct {
			OK   bool
			Data struct{ ID string }
		}
		require.NoError(t, json.Unmarshal([]byte(out), &result))
		require.True(t, result.OK)
		require.Regexp(t, "^[0-7][0-9A-HJKMNP-TV-Z]{25}$", result.Data.ID)
		return result.Data.ID
	}
	id := mint()
	assert.NotEqual(t, id, mint())
	for _, bad := range []string{
		"", id[1:], id + "0", "8" + id[1:], "0i" + id[2:], "0O" + id[2:], "0\x00" + id[2:],
		"-" + id[1:], " " + id[1:], "\xef\xbb\xbf" + id[3:], "0\xff" + id[2:],
		"0é\xff" + id[4:], id[:25] + "\xc3", id[:24] + "\r\n", id[:25] + "\r",
		"é" + id[2:], "e\u0301" + id[3:], "0\xed\xa0\x80" + id[4:], "0\xe9" + id[2:],
	} {
		for _, args := range [][]string{{"message", "status", bad}, {"send", "--message-id", bad, "boss", "x"}} {
			out, _, err := runOut(t, lookup, args...)
			require.Error(t, err)
			assert.Contains(t, out, "bad_request")
		}
	}
	const ok = `{"ok":true,"data":{"state":"queued"}}`
	sent := fakeDaemon(t, e, ok)
	out, err := runStdin(t, lookup, "order\n", "send", "--message-id", id, "boss", "-")
	require.NoError(t, err)
	assert.JSONEq(t, ok, out)
	require.Len(t, sent, 1)
	assert.JSONEq(t, `{"v":1,"op":"send","args":{"to":"boss","body":"order\n","message_id":"`+id+`","caller_pane":"w14:p1"}}`, <-sent)
}

func TestMessageStatusByIDNeverEnqueues(t *testing.T) {
	t.Parallel()
	e := newDaemonEnvWith(t, paneHerdr("w14:p1"))
	const ok = `{"ok":true,"data":{"state":"dispatching","attempts":1}}`
	sent := fakeDaemon(t, e, ok)
	id := strings.Repeat("0", 26)
	out, _, err := runOut(t, e.lookup(map[string]string{"HERDR_PANE_ID": "w14:p1"}), "message", "status", id)
	require.NoError(t, err)
	oneJSONObject(t, out)
	assert.JSONEq(t, ok, out)
	require.Len(t, sent, 1)
	assert.JSONEq(t, `{"v":1,"op":"message.status","args":{"id":"`+id+`"}}`, <-sent)
}

func TestSkillSavesIDBeforeSend(t *testing.T) {
	t.Parallel()
	section := skillSection(t, "## Run a command")
	mint := strings.Index(section, "message new-id")
	save := strings.Index(section, "Save")
	send := strings.Index(section, "send --message-id")
	require.GreaterOrEqual(t, mint, 0)
	assert.Greater(t, save, mint)
	assert.Greater(t, send, save)
	unknown := skillSection(t, "## After an unknown outcome")
	assert.Contains(t, unknown, "message status")
	assert.Contains(t, unknown, "message_unavailable")
}
