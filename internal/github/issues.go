package github

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// Issues are a repo's open issues: the exact count, and the most recently updated (#278).
type Issues struct {
	Count  int
	List   []snapshot.Issue
	Closes map[int][]int // local issue numbers by open PR number
}

type ghLinks struct {
	Number                  int                     `json:"number"`
	ClosingIssuesReferences struct{ Nodes []ghRef } `json:"closingIssuesReferences"`
}

// ghIssue is one open issue as GraphQL lists it.
type ghIssue struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Labels struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	} `json:"labels"`
}

// issueList keeps each issue once, with no empty label and its title cut to
// the snapshot's bound; a number no snapshot can carry is ErrOutput.
func issueList(count int, nodes []ghIssue, prs []ghLinks, repo string) (Issues, error) {
	out := Issues{Count: count}
	if len(prs) > 0 {
		out.Closes = make(map[int][]int, len(prs))
		for _, pr := range prs {
			out.Closes[pr.Number] = closes(pr.ClosingIssuesReferences.Nodes, repo)
		}
	}
	for _, n := range nodes {
		if n.Number < 1 || n.Number > MaxPRNumber {
			return Issues{}, fmt.Errorf("%w: issue number %d", ErrOutput, n.Number)
		}
		if slices.ContainsFunc(out.List, func(i snapshot.Issue) bool { return i.Number == n.Number }) {
			continue
		}
		issue := snapshot.Issue{Number: n.Number, Title: title(n.Title)}
		for _, l := range n.Labels.Nodes {
			if name := title(l.Name); name != "" {
				issue.Labels = append(issue.Labels, name)
			}
		}
		out.List = append(out.List, issue)
	}
	return out, nil
}

// title is s as valid UTF-8, cut on a rune boundary to snapshot.MaxTitle bytes.
func title(s string) string {
	s = strings.ToValidUTF8(s, "")
	for len(s) > snapshot.MaxTitle {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// closes are the numbers of the issues in repo that refs name, each once;
// GitHub matches owner and name in any case.
func closes(refs []ghRef, repo string) []int {
	var out []int
	for _, r := range refs {
		if r.Number >= 1 && r.Number <= MaxPRNumber && strings.EqualFold(r.Repository.NameWithOwner, repo) && !slices.Contains(out, r.Number) {
			out = append(out, r.Number)
		}
	}
	return out
}
