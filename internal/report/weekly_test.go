package report_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/herdr"
	"github.com/abanna/herdr-agentisan/internal/herdr/herdrtest"
	"github.com/abanna/herdr-agentisan/internal/report"
)

const weekWindow = `{"used_percent":12.5,"window_minutes":10080,"resets_at":1761070000}`

func weeklyCount(primary, secondary string) string {
	count := strings.Replace(tokenCount(24610, window), "2026-10-10T07:00:00.000Z", "2025-10-21T16:59:59.123Z", 1)
	return strings.Replace(count, "null", `{"limit_id":"codex","primary":`+primary+`,"secondary":`+secondary+`}`, 1)
}

func weeklyPush(t *testing.T, content string, now time.Time, ctx string) string {
	t.Helper()
	srv := herdrtest.Start(t, fakeHerdr([]fakePane{{id: "w15:p4", shell: 600, pgid: 899, fg: []uint32{899, 900}}}))
	pane := report.Pane{SocketPath: srv.Path, PaneID: "w15:p4", Lineage: codexLineage(embeddedProcs(), embeddedArgv), Now: func() time.Time { return now }}
	hook := eventHook(transcript(t, content), "Stop")
	_, err := report.Codex(t.Context(), herdr.Client{SocketPath: srv.Path}, pane, strings.NewReader(hook))
	require.NoError(t, err)
	reqs := srv.Requests()
	require.Equal(t, []string{process, reportM}, methods(reqs))
	var got herdr.PaneMetadata
	require.NoError(t, json.Unmarshal(reqs[1].Params, &got))
	require.Equal(t, ctx, got.Tokens["ctx"])
	require.Equal(t, "gpt-5", got.Tokens["model"])
	return got.Tokens["codex_week"]
}

func TestCodexWeeklyWindow(t *testing.T) {
	t.Parallel()
	count := weeklyCount(weekWindow, "null")
	const want = "13@1761070000@1761065999123"
	require.Equal(t, want, weeklyPush(t, count, reportedAt(), "5"))
	for _, junk := range []string{"\xef\xbb\xbf", "\xff", "\x00", "\xc3", "\r"} {
		require.Equal(t, want, weeklyPush(t, lines(count+"\r", junk+count), reportedAt(), "5"))
	}
	require.Equal(t, want, weeklyPush(t, lines(count, strings.Replace(count, "codex", "other", 1), "{"), reportedAt().Add(time.Hour), "5"))
	require.Equal(t, want, weeklyPush(t, withoutInfo(count), reportedAt(), ""))
	for _, pct := range []string{"0", "100"} {
		other := strings.Replace(weekWindow, "12.5", pct, 1)
		require.Equal(t, pct+"@1761070000@1761065999123", weeklyPush(t, weeklyCount("false", other), reportedAt(), "5"))
	}
}

func TestCodexWeeklyShapeKeepsContext(t *testing.T) {
	t.Parallel()
	count := weeklyCount(weekWindow, "null")
	for _, bad := range []string{
		strings.Replace(count, "codex", "api", 1), strings.Replace(count, "10080", "300", 1),
		strings.Replace(count, "1761070000", "1761066000", 1), strings.Replace(count, "1761070000", "1761070000000", 1),
		strings.Replace(count, "1761070000", "1762070000", 1), strings.Replace(count, "2025-", "2027-", 1),
		strings.Replace(count, "2025-", "bad-", 1), strings.Replace(count, "12.5", "null", 1),
		strings.Replace(count, "12.5", "101", 1), strings.Replace(count, "12.5", "1e500", 1),
		strings.Replace(count, "12.5", `"1"`, 1), strings.Replace(count, "12.5", "-1", 1),
		strings.Replace(tokenCount(24610, window), `,"rate_limits":null`, "", 1),
		strings.Replace(tokenCount(24610, window), "null", "false", 1),
	} {
		require.Empty(t, weeklyPush(t, bad, reportedAt(), "5"), bad)
	}
	require.Empty(t, weeklyPush(t, lines(count, weeklyCount("null", "null")), reportedAt(), "5"))
	require.Equal(t, "13@1761070000@1761065999123", weeklyPush(t, weeklyCount("[]", weekWindow), reportedAt(), "5"))
}

func withoutInfo(count string) string {
	before, _, _ := strings.Cut(count, `"info":`)
	_, limits, _ := strings.Cut(count, `"rate_limits":`)
	return before + `"info":null,"rate_limits":` + limits
}

func TestCodexWeeklyReplay(t *testing.T) {
	t.Parallel()
	count := weeklyCount(weekWindow, "null")
	const want = "13@1761070000@1761065999123"
	primary := strings.NewReplacer("59.123Z", "55.123Z", "12.5", "99").Replace(count)
	secondary := strings.NewReplacer("59.123Z", "59.122Z", "12.5", "0").Replace(weeklyCount("null", weekWindow))
	for _, replay := range []string{primary, secondary, withoutInfo(secondary)} {
		require.Equal(t, want, weeklyPush(t, lines(replay, count), reportedAt(), "5"))
		require.Equal(t, want, weeklyPush(t, lines(count, replay), reportedAt(), "5"))
	}
	require.Empty(t, weeklyPush(t, lines(weeklyCount("null", "null"), primary), reportedAt(), "5"))
	require.Empty(t, weeklyPush(t, lines(strings.Replace(count, "2025-", "2027-", 1), primary), reportedAt(), "5"))
}
