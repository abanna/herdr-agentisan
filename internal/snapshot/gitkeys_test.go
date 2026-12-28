package snapshot_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// gitDoc is a snapshot whose project carries the git view's keys (#278),
// with project standing in for the project object.
func gitDoc(project string) string {
	return `{"v": 1, "at": "2026-10-09T17:19:00Z", "team": "agentisan", "project": ` + project + `, "groups": []}`
}

// TestDecodeReadsTheGitKeys: the repo, the open issues and each PR's
// title, draft mark and closed issues decode as sent (#278), and its head
// commit (#267).
func TestDecodeReadsTheGitKeys(t *testing.T) {
	t.Parallel()
	s, err := snapshot.Decode(strings.NewReader(gitDoc(`{"github": "abanna/herdr-agentisan", "prs": [
		{"number": 263, "ci": "success", "codex": "approved", "merge": "clean", "title": "fix(workforce): Warn", "draft": true, "closes": [216], "head": "e829602aa1b2c3d4e5f60718293a4b5c6d7e8f90"}],
		"issues": 2, "issue_list": [{"number": 280, "title": "Dashboard: show the boss's model", "labels": ["enhancement"]}, {"number": 278, "title": "a git view"}]}`)))
	require.NoError(t, err)
	assert.Equal(t, &snapshot.Project{
		GitHub: "abanna/herdr-agentisan",
		PRs: []snapshot.PR{{
			Number: 263, CI: snapshot.CISuccess, Codex: snapshot.CodexApproved, Merge: snapshot.MergeClean,
			Title: "fix(workforce): Warn", Draft: true, Closes: []int{216},
			Head: "e829602aa1b2c3d4e5f60718293a4b5c6d7e8f90",
		}},
		Issues:    new(2),
		IssueList: []snapshot.Issue{{Number: 280, Title: "Dashboard: show the boss's model", Labels: []string{"enhancement"}}, {Number: 278, Title: "a git view"}},
	}, s.Project)
}

// TestDecodeRefusesBadGitKeys: a repo that is not owner/name, an issue
// with no number, listed twice or with a title past MaxTitle, a PR title
// past it, a closed issue below 1, and a key an issue does not have.
func TestDecodeRefusesBadGitKeys(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", snapshot.MaxTitle+1)
	pr := func(extra string) string {
		return `{"prs": [{"number": 1, "ci": "success", "codex": "pending", "merge": "clean"` + extra + `}]}`
	}
	for name, project := range map[string]string{
		"a repo with no name":      `{"github": "abanna"}`,
		"a repo with a path":       `{"github": "abanna/herdr/x"}`,
		"a repo with a space":      `{"github": "abanna/herdr agentisan"}`,
		"an issue numbered 0":      `{"issue_list": [{"number": 0, "title": "x"}]}`,
		"an issue listed twice":    `{"issue_list": [{"number": 5, "title": "x"}, {"number": 5, "title": "y"}]}`,
		"an issue title too long":  `{"issue_list": [{"number": 5, "title": "` + long + `"}]}`,
		"a label too long":         `{"issue_list": [{"number": 5, "title": "x", "labels": ["` + long + `"]}]}`,
		"an unknown issue key":     `{"issue_list": [{"number": 5, "title": "x", "state": "open"}]}`,
		"a PR title too long":      pr(`, "title": "` + long + `"`),
		"a PR closing issue 0":     pr(`, "closes": [0]`),
		"an unknown PR key":        pr(`, "branch": "main"`),
		"labels that are a string": `{"issue_list": [{"number": 5, "title": "x", "labels": "bug"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := snapshot.Decode(strings.NewReader(gitDoc(project)))
			require.ErrorIs(t, err, snapshot.ErrInvalid)
		})
	}
}
