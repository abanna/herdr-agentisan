package github_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/github"
	"github.com/abanna/herdr-agentisan/internal/github/ghtest"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// TestParseIssuesLists: the open issues as GraphQL lists them, newest
// first, each with its title and labels, beside the exact count (#278).
func TestParseIssuesLists(t *testing.T) {
	t.Parallel()
	got, err := github.ParseOpenIssues([]byte(recorded(t, "issue-list.json")), repo)
	require.NoError(t, err)
	assert.Equal(t, github.Issues{Count: 33, List: []snapshot.Issue{
		{Number: 280, Title: "Dashboard: show the boss's model and version, effort, mode and 5 h / 7 day limits in the boss section"},
		{Number: 278, Title: "dashboard: a git view of issues, PRs and related state"},
		{Number: 267, Title: "team digest: one command that prints the boss's whole wake as one compact block, so no boss retypes sixty lines of helpers", Labels: []string{"enhancement"}},
	}}, got, "recorded from abanna/herdr-agentisan on 2026-12-15, trimmed to three")
}

// TestParseIssuesCleansTitles: a title is cut to the snapshot's MaxTitle
// bytes on a rune boundary, and an issue listed twice or with an empty
// label is kept once and without it; one with no number a snapshot can
// carry is ErrOutput.
func TestParseIssuesCleansTitles(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", snapshot.MaxTitle)
	raw := `{"data":{"repository":{"issues":{"totalCount":2,"nodes":[{"number":7,"title":"` + long + `","labels":{"nodes":[{"name":""},{"name":"bug"}]}},{"number":7,"title":"again","labels":{"nodes":[]}}]}}}}`
	got, err := github.ParseOpenIssues([]byte(raw), repo)
	require.NoError(t, err)
	require.Len(t, got.List, 1)
	assert.LessOrEqual(t, len(got.List[0].Title), snapshot.MaxTitle)
	assert.True(t, utf8.ValidString(got.List[0].Title) && strings.HasPrefix(long, got.List[0].Title), "cut on a rune boundary")
	assert.Equal(t, []string{"bug"}, got.List[0].Labels)
	for name, raw := range map[string]string{
		"an issue numbered 0":  `{"data":{"repository":{"issues":{"totalCount":1,"nodes":[{"number":0,"title":"x"}]}}}}`,
		"an issue past an int": `{"data":{"repository":{"issues":{"totalCount":1,"nodes":[{"number":2147483648,"title":"x"}]}}}}`,
		"nodes as an object":   `{"data":{"repository":{"issues":{"totalCount":1,"nodes":{}}}}}`,
	} {
		_, err := github.ParseOpenIssues([]byte(raw), repo)
		require.ErrorIs(t, err, github.ErrOutput, name)
	}
}

// TestParseOpenPRsCutsTitles: a PR's title is cut to the snapshot's
// MaxTitle bytes on a rune boundary, as an issue's is (#278).
func TestParseOpenPRsCutsTitles(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("界", snapshot.MaxTitle)
	got, err := github.ParseOpenPRs([]byte(`[{"number":5,"mergeStateStatus":"CLEAN","title":"` + long + `"}]`))
	require.NoError(t, err)
	require.Len(t, got.PRs, 1)
	title := got.PRs[0].Title
	assert.LessOrEqual(t, len(title), snapshot.MaxTitle)
	assert.Greater(t, len(title), snapshot.MaxTitle-utf8.UTFMax, "cut no further than one rune")
	assert.True(t, utf8.ValidString(title) && strings.HasPrefix(long, title), "cut on a rune boundary")
}

// TestOpenPRsKeepTitleAndDraft covers the fields from gh pr list.
// TestSnapshotCarriesTheGitView checks the join with the issues query.
func TestOpenPRsKeepTitleAndDraft(t *testing.T) {
	t.Parallel()
	f := ghtest.New(t)
	f.Answer(t, `[{"number":263,"title":"fix(workforce): Warn","isDraft":true,"mergeStateStatus":"CLEAN"},
		{"number":200,"title":"feat(board)","isDraft":false,"mergeStateStatus":"DIRTY"}]`, "{}")
	open, err := runner(f).OpenPRs(t.Context(), repo)
	require.NoError(t, err)
	prs := open.Headers()
	require.Len(t, prs, 2)
	assert.Equal(t, snapshot.PR{Number: 200, CI: snapshot.CIPending, Codex: snapshot.CodexPending, Merge: snapshot.MergeDirty, Title: "feat(board)"}, prs[0])
	assert.Equal(t, snapshot.PR{
		Number: 263, CI: snapshot.CIPending, Codex: snapshot.CodexPending, Merge: snapshot.MergeClean,
		Title: "fix(workforce): Warn", Draft: true,
	}, prs[1])
}
