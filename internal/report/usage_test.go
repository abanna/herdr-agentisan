package report_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/report"
)

// pushedTokens are the tokens one statusline report of in sets.
func pushedTokens(t *testing.T, in string) map[string]string {
	t.Helper()
	srv := herdrtest.Start(t, okReply)
	pane := report.Pane{SocketPath: srv.Path, PaneID: "w14:p1", Now: reportedAt}
	_, err := report.Statusline(t.Context(), herdr.Client{SocketPath: srv.Path}, pane, strings.NewReader(in))
	require.NoError(t, err)
	require.Len(t, srv.Requests(), 1)
	var meta herdr.PaneMetadata
	require.NoError(t, json.Unmarshal(srv.Requests()[0].Params, &meta))
	return meta.Tokens
}

// TestStatuslineReportsUsage (#280): a statusline with a model reports the
// session's effort, fast mode and two rate limits as the usage token's four
// words. One that is absent or not in its documented shape is "-", and
// silences neither the others nor ctx.
func TestStatuslineReportsUsage(t *testing.T) {
	t.Parallel()
	const five, seven = `"five_hour":{"used_percentage":23.5,"resets_at":1738425600}`, `"seven_day":{"used_percentage":41.2,"resets_at":1738857600}`
	limits := func(windows string) string { return `"rate_limits":{` + windows + `}` }
	for name, tc := range map[string]struct{ fields, want string }{
		"all of them":              {`"effort":{"level":"high"},"fast_mode":false,` + limits(five+","+seven), "high off 24@1738425600 41@1738857600"},
		"none of them":             {"", ""},
		"fast mode on":             {`"fast_mode":true`, "- on - -"},
		"a level this build lacks": {`"effort":{"level":"ultra"}`, "ultra - - -"},
		"nulls":                    {`"effort":null,"fast_mode":null,"rate_limits":null`, ""},
		"effort as a string":       {`"effort":"high","fast_mode":true`, "- on - -"},
		"a level of two words":     {`"effort":{"level":"very high"}`, ""},
		"a level past the bound":   {`"effort":{"level":"` + strings.Repeat("x", 25) + `"}`, ""},
		"fast mode as a string":    {`"fast_mode":"on"`, ""},
		"the 7 day window alone":   {limits(seven), "- - - 41@1738857600"},
		"one window misshapen":     {limits(`"five_hour":7,` + seven), "- - - 41@1738857600"},
		"the bounds":               {limits(`"five_hour":{"used_percentage":0,"resets_at":1},"seven_day":{"used_percentage":100,"resets_at":1}`), "- - 0@1 100@1"},
		"outside the bounds":       {limits(`"five_hour":{"used_percentage":-1,"resets_at":1},"seven_day":{"used_percentage":100.1,"resets_at":1}`), ""},
		"no reset time":            {limits(`"five_hour":{"used_percentage":5},"seven_day":{"resets_at":1}`), ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in := `{"model":{"id":"claude-opus-5-5"},"context_window":{"used_percentage":7}`
			if tc.fields != "" {
				in += "," + tc.fields
			}
			tokens := pushedTokens(t, in+"}")
			assert.Equal(t, tc.want, tokens["usage"])
			assert.Equal(t, "7", tokens["ctx"], "ctx is reported whatever they hold")
		})
	}
}

// TestStatuslineDropsAResetJSONCannotHold (#280): a reset time past the last
// second of year 9999, as one in milliseconds is, is dropped with its window
// alone: no snapshot could carry it.
func TestStatuslineDropsAResetJSONCannotHold(t *testing.T) {
	t.Parallel()
	for resets, want := range map[string]string{
		"1798000000000":        "high - - 41@1738857600", // the review's: milliseconds
		"253402300799":         "high - 23@253402300799 41@1738857600",
		"253402300800":         "high - - 41@1738857600",
		"9223372036854775807":  "high - - 41@1738857600",
		"9223372036854775808":  "high - - 41@1738857600",
		"-9223372036854775808": "high - - 41@1738857600",
	} {
		tokens := pushedTokens(t, `{"model":{"id":"claude-opus-5-5"},"context_window":{"used_percentage":42},"effort":{"level":"high"},`+
			`"rate_limits":{"five_hour":{"used_percentage":23,"resets_at":`+resets+`},"seven_day":{"used_percentage":41,"resets_at":1738857600}}}`)
		assert.Equal(t, want, tokens["usage"], resets)
		assert.Equal(t, "42", tokens["ctx"], resets)
		assert.Equal(t, "claude-opus-5-5", tokens["model"], resets)
	}
}

// TestUsageIsClearedWithoutAModel (#280): model_at dates the usage, so a
// report with no model clears it. TestCodexPushesTheModelAlone pins that a
// Codex's report clears it too.
func TestUsageIsClearedWithoutAModel(t *testing.T) {
	t.Parallel()
	tokens := pushedTokens(t, `{"effort":{"level":"high"},"context_window":{"used_percentage":7}}`)
	got, sent := tokens["usage"]
	assert.True(t, sent, "the key is sent, so herdr clears it")
	assert.Empty(t, got)
}
