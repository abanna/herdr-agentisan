package dashboard_test

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/abanna/herdr-agentisan/internal/dashboard"
	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

var keyG = tea.KeyPressMsg{Code: 'g', Text: "g"}

// namesFocuser records whom each focus asked for.
type namesFocuser struct {
	mu  sync.Mutex
	got []string
}

func (f *namesFocuser) Focus(_ context.Context, a snapshot.Agent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, a.Name)
	return nil
}

// gitModel is a w x h model on snap with the git view open.
func gitModel(t *testing.T, snap *snapshot.Snapshot, f dashboard.Focuser, w, h int) dashboard.Model {
	t.Helper()
	src := &script{steps: []func() (snapshot.Snapshot, error){serve(snap)}}
	m := started(t, config(src, f), w, h)
	m, _ = press(t, m, keyG)
	require.True(t, m.Frame().Git.Open, "g opens the git view")
	return m
}

func view(m dashboard.Model) string {
	return dashboard.Render(m.Frame(), m.Width(), m.Height(), plain)
}

// TestGitViewListsPRsAndIssues (#278): g shows the open PRs, each with its
// title, its merge state or "draft", the issue it closes and the seats on
// it, then the open issues with their labels and seats; a seat is on a row
// when its item names it, or, for a PR, the issue it closes.
func TestGitViewListsPRsAndIssues(t *testing.T) {
	t.Parallel()
	out := view(gitModel(t, fixture(t, "full"), nil, 120, 40))
	for _, want := range []string{
		"GIT · acme/agentisan", "PULL REQUESTS · 5 open", "ISSUES · 14 open · updated first",
		"feat(release): cut 2.4", "draft",
		"#868", "codex", "release", "boss", "+8 more on GitHub",
	} {
		assert.Contains(t, out, want)
	}
	row := func(prefix string) string {
		for _, l := range lines(out) {
			if strings.HasPrefix(l, "│ "+prefix) {
				return l
			}
		}
		return ""
	}
	assert.Contains(t, row("#882"), "codex", "PR 882 closes #868, which codex names")
	assert.Contains(t, row("#867"), "boss", "the boss's item names #867")
	assert.NotContains(t, row("#878"), "✓", "a draft never shows a ✓")
}

// TestGitViewKeys (#278): ↑↓ walk the PRs, then the issues, and stop at
// either end; the footer shows the selected row's link; Enter jumps to its
// first seat, and does nothing on a row with none; g, esc and ← close it.
func TestGitViewKeys(t *testing.T) {
	t.Parallel()
	f := &namesFocuser{}
	m := gitModel(t, fixture(t, "full"), f, 120, 40)
	assert.Contains(t, view(m), "https://github.com/acme/agentisan/pull/878")
	m, _ = press(t, m, keyUp)
	assert.Equal(t, 0, m.Frame().Git.Selected, "stops at the first row")
	m, _ = press(t, m, repeat(keyDown, 1)...)
	m, cmd := press(t, m, keyEnter)
	require.NotNil(t, cmd, "PR 882 has a seat")
	cmd()
	assert.Equal(t, []string{"codex"}, f.got)
	m, _ = press(t, m, repeat(keyDown, 3)...)
	_, cmd = press(t, m, keyEnter)
	assert.Nil(t, cmd, "PR 887 has no seat")
	m, _ = press(t, m, repeat(keyDown, 100)...)
	assert.Equal(t, 5+6-1, m.Frame().Git.Selected, "stops at the last issue")
	assert.Contains(t, view(m), "https://github.com/acme/agentisan/issues/")
	for _, k := range []tea.KeyPressMsg{keyG, keyEsc, keyLeft} {
		closed, _ := press(t, m, k)
		assert.False(t, closed.Frame().Git.Open, "%s closes it", k.String())
	}
}

func TestGitViewRefresh(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		down int
		edit func(*snapshot.Project)
		want int
		link string
	}{
		"PR shifts":             {1, func(p *snapshot.Project) { p.PRs = p.PRs[1:] }, 0, "/pull/882"},
		"PR closes above issue": {7, func(p *snapshot.Project) { p.PRs = p.PRs[1:] }, 6, "/issues/868"},
		"issue promoted": {7, func(p *snapshot.Project) {
			p.IssueList[0], p.IssueList[2] = p.IssueList[2], p.IssueList[0]
			p.PRs[0].Number = 868 // same number, different kind
		}, 5, "/issues/868"},
		"selected gone": {7, func(p *snapshot.Project) { p.IssueList = slices.Delete(p.IssueList, 2, 3) }, 7, "/issues/867"},
		"last gone":     {10, func(p *snapshot.Project) { p.IssueList = p.IssueList[:5] }, 9, "/issues/860"},
		"empty":         {7, func(p *snapshot.Project) { p.PRs, p.IssueList = nil, nil }, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			next := fixture(t, "full")
			tc.edit(next.Project)
			f := &namesFocuser{}
			src := &script{steps: []func() (snapshot.Snapshot, error){serve(fixture(t, "full")), serve(next)}}
			cfg := config(src, f)
			cfg.Interval = time.Millisecond
			m, tick := startedPolling(t, cfg, 120, 40)
			m, _ = press(t, m, keyG)
			m, _ = press(t, m, repeat(keyDown, tc.down)...)
			require.Equal(t, tc.down, m.Frame().Git.Selected)
			m, _ = pollOnce(t, m, tick)
			assert.Equal(t, dashboard.GitFrame{Open: true, Selected: tc.want}, m.Frame().Git)
			_, cmd := press(t, m, keyEnter)
			if tc.link == "" {
				assert.NotContains(t, view(m), "https://")
				assert.Nil(t, cmd)
				return
			}
			assert.Contains(t, view(m), "https://github.com/acme/agentisan"+tc.link)
			if tc.link == "/issues/868" {
				require.NotNil(t, cmd)
				cmd()
				assert.Equal(t, []string{"codex"}, f.got)
			}
		})
	}
}

func TestGitViewRefreshScroll(t *testing.T) {
	t.Parallel()
	snap, next := fixture(t, "full"), fixture(t, "full")
	next.Project.PRs = next.Project.PRs[1:]
	src := &script{steps: []func() (snapshot.Snapshot, error){serve(snap), serve(snap), serve(next)}}
	cfg := config(src, nil)
	cfg.Interval = time.Millisecond
	m, tick := startedPolling(t, cfg, 80, 9)
	m, _ = press(t, m, keyG)
	m, _ = press(t, m, repeat(keyDown, 30)...)
	before := m.Frame().Git
	require.Positive(t, before.Past)
	m, tick = pollOnce(t, m, tick)
	assert.Equal(t, before, m.Frame().Git)
	m, _ = pollOnce(t, m, tick)
	assert.Zero(t, m.Frame().Git.Past)
	assert.Contains(t, view(m), "▸#851")
}

func openPollingGit(t *testing.T, height int, steps ...func() (snapshot.Snapshot, error)) (dashboard.Model, tea.Cmd, *namesFocuser) {
	t.Helper()
	f := &namesFocuser{}
	cfg := config(&script{steps: steps}, f)
	cfg.Interval = time.Millisecond
	m, tick := startedPolling(t, cfg, 120, height)
	m, _ = press(t, m, keyG)
	require.True(t, m.Frame().Git.Open)
	return m, tick, f
}

func TestGitViewRefreshFailedPoll(t *testing.T) {
	t.Parallel()
	m, tick, f := openPollingGit(t, 40, serve(fixture(t, "full")), fail(snapshot.ErrUnavailable))
	m, _ = press(t, m, repeat(keyDown, 7)...)
	before := m.Frame()
	require.Contains(t, view(m), "/issues/868")
	m, _ = pollOnce(t, m, tick)
	assert.Same(t, before.Snapshot, m.Frame().Snapshot)
	assert.Equal(t, before.Git, m.Frame().Git)
	assert.Contains(t, view(m), "/issues/868")
	_, cmd := press(t, m, keyEnter)
	require.NotNil(t, cmd)
	cmd()
	assert.Equal(t, []string{"codex"}, f.got)
}

func TestGitViewRefreshPRLinks(t *testing.T) {
	t.Parallel()
	next := fixture(t, "full")
	prs := next.Project.PRs
	prs[1], prs[3] = prs[3], prs[1]
	prs[3].Title, prs[3].Draft, prs[3].Closes = "updated release", true, []int{867}
	m, tick, f := openPollingGit(t, 40, serve(fixture(t, "full")), serve(next))
	m, _ = press(t, m, keyDown)
	require.Contains(t, view(m), "/pull/882")
	m, _ = pollOnce(t, m, tick)
	assert.Equal(t, 3, m.Frame().Git.Selected)
	assert.Contains(t, view(m), "/pull/882")
	assert.Contains(t, gitRowOf(view(m), "#882"), "updated release")
	_, cmd := press(t, m, keyEnter)
	require.NotNil(t, cmd)
	cmd()
	assert.Equal(t, []string{"boss"}, f.got)
}

func TestGitViewRefreshEmptyScroll(t *testing.T) {
	t.Parallel()
	empty := fixture(t, "full")
	empty.Project = &snapshot.Project{}
	m, tick, _ := openPollingGit(t, 9, serve(empty), serve(empty), serve(fixture(t, "full")))
	m, _ = press(t, m, keyDown, keyDown)
	before := m.Frame().Git
	require.Positive(t, before.Past)
	m, tick = pollOnce(t, m, tick)
	assert.Equal(t, before, m.Frame().Git)
	m, _ = pollOnce(t, m, tick)
	assert.Zero(t, m.Frame().Git.Past)
	assert.Contains(t, view(m), "▸#878")
}

func TestGitViewRefreshWithoutSnapshot(t *testing.T) {
	t.Parallel()
	m, tick, _ := openPollingGit(t, 40, fail(snapshot.ErrUnavailable), serve(fixture(t, "full")))
	require.Nil(t, m.Frame().Snapshot)
	m, _ = pollOnce(t, m, tick)
	assert.Contains(t, view(m), "/pull/878")
}

func TestGitViewRefreshWithoutProject(t *testing.T) {
	t.Parallel()
	missing := fixture(t, "full")
	missing.Project = nil
	m, tick, _ := openPollingGit(t, 40, serve(missing), serve(fixture(t, "full")))
	assert.Contains(t, view(m), "repo not reported")
	m, _ = pollOnce(t, m, tick)
	assert.Contains(t, view(m), "/pull/878")
}

// TestGitViewClicks (#278): a click on a row selects it, and on ◀ back
// closes the view.
func TestGitViewClicks(t *testing.T) {
	t.Parallel()
	m := gitModel(t, fixture(t, "full"), nil, 120, 40)
	at := -1
	for y, l := range lines(view(m)) {
		if strings.Contains(l, "#884") {
			at = y
		}
	}
	require.GreaterOrEqual(t, at, 0)
	m, _ = update(t, m, tea.MouseClickMsg{Button: tea.MouseLeft, X: 4, Y: at})
	assert.Equal(t, 2, m.Frame().Git.Selected)
	back := -1
	for y, l := range lines(view(m)) {
		if strings.Contains(l, "◀ back") {
			back = y
		}
	}
	m, _ = update(t, m, tea.MouseClickMsg{Button: tea.MouseLeft, X: 3, Y: back})
	assert.False(t, m.Frame().Git.Open, "◀ back closes it")
}

// TestGitViewScrollsToTheSelection (#278): with more rows than the screen
// holds, the selected row stays on screen as ↓ walks past the bottom.
func TestGitViewScrollsToTheSelection(t *testing.T) {
	t.Parallel()
	snap := fixture(t, "full")
	p := *snap.Project
	p.IssueList = nil
	for n := 40; n >= 1; n-- {
		p.IssueList = append(p.IssueList, snapshot.Issue{Number: n, Title: "issue " + strconv.Itoa(n)})
	}
	snap.Project = &p
	m := gitModel(t, snap, nil, 80, 24)
	for range 30 {
		m, _ = press(t, m, keyDown)
		want := "▸"
		assert.Contains(t, view(m), want, "selection %d is drawn", m.Frame().Git.Selected)
	}
	assert.Contains(t, view(m), "▸#15 ", "the 31st row, issue 15, is selected and drawn")
}

// TestGitViewSaysWhatIsNotReported (#278): a repo, PR list, issue count or
// issue list not reported is said so in its box's title, which every
// height draws, and never counted as none or zero (snapshot.Project, A29).
func TestGitViewSaysWhatIsNotReported(t *testing.T) {
	t.Parallel()
	zero, many := 0, 40
	for name, tc := range map[string]struct {
		p          snapshot.Project
		want, none []string
	}{
		"nothing reported": {want: []string{"GIT · repo not reported", "PULL REQUESTS · not reported", "ISSUES · not reported"}, none: []string{"no GitHub repo", "0 open", "none open", "https://"}},
		"the PRs failed, no issues": {
			p:    snapshot.Project{GitHub: "acme/app", Issues: &zero},
			want: []string{"PULL REQUESTS · not reported", "ISSUES · none open"}, none: []string{"0 open"},
		},
		"no PRs, the issues failed": {
			p:    snapshot.Project{GitHub: "acme/app", PRs: []snapshot.PR{}},
			want: []string{"PULL REQUESTS · none open", "ISSUES · not reported"}, none: []string{"0 open"},
		},
		"a count with no list": {
			p:    snapshot.Project{GitHub: "acme/app", PRs: []snapshot.PR{}, Issues: &many},
			want: []string{"ISSUES · 40 open · not listed"}, none: []string{"not reported"},
		},
		"a list with no count": {
			p:    snapshot.Project{GitHub: "acme/app", PRs: []snapshot.PR{}, IssueList: []snapshot.Issue{{Number: 3, Title: "x"}}},
			want: []string{"ISSUES · updated first", "#3"}, none: []string{"not reported", " open · updated"},
		},
	} {
		for _, size := range [][2]int{{80, 9}, {80, 24}, {120, 40}} {
			snap := fixture(t, "full")
			p := tc.p
			snap.Project = &p
			out := view(gitModel(t, snap, nil, size[0], size[1]))
			for _, w := range tc.want {
				if size[1] > 9 || !strings.HasPrefix(w, "ISSUES") {
					assert.Contains(t, out, w, "%s at %dx%d", name, size[0], size[1])
				}
			}
			for _, w := range tc.none {
				assert.NotContains(t, out, w, "%s at %dx%d", name, size[0], size[1])
			}
		}
	}
}

// TestGitViewNeverCutsACount (#278): at any width a box's title shows its
// count whole, with what it counts, or not at all.
func TestGitViewNeverCutsACount(t *testing.T) {
	t.Parallel()
	count := regexp.MustCompile(`· \d`)
	whole := regexp.MustCompile(`· \d+ open`)
	for w := 8; w <= 60; w++ {
		for _, l := range lines(view(gitModel(t, fixture(t, "full"), nil, w, 24))) {
			if strings.Contains(l, "╭─") && count.MatchString(l) {
				assert.Regexp(t, whole, l, "width %d", w)
			}
		}
	}
}

// gitRowOf is the git view's row that starts with prefix, or "".
func gitRowOf(out, prefix string) string {
	for _, l := range lines(out) {
		if strings.HasPrefix(l, "│ "+prefix) || strings.HasPrefix(l, "│▸"+prefix) {
			return l
		}
	}
	return ""
}

// TestGitViewShowsWhatFollowsTheLastRow (#278): the last row brings what
// follows it into view: "+n more" under the issues, and the issues' box
// when there are none to select.
func TestGitViewShowsWhatFollowsTheLastRow(t *testing.T) {
	t.Parallel()
	count, zero := 129, 0
	snap := fixture(t, "full")
	p := *snap.Project
	p.Issues, p.IssueList = &count, nil
	for n := 100; n >= 1; n-- {
		p.IssueList = append(p.IssueList, snapshot.Issue{Number: n, Title: "issue " + strconv.Itoa(n)})
	}
	snap.Project = &p
	m, _ := press(t, gitModel(t, snap, nil, 80, 24), repeat(keyDown, 200)...)
	assert.Contains(t, view(m), "+29 more on GitHub")

	snap = fixture(t, "full")
	p = snapshot.Project{GitHub: "acme/app", Issues: &zero}
	for n := 1; n <= 30; n++ {
		p.PRs = append(p.PRs, snapshot.PR{Number: n, CI: snapshot.CISuccess, Codex: snapshot.CodexPending, Merge: snapshot.MergeClean, Title: "pr"})
	}
	snap.Project = &p
	m, _ = press(t, gitModel(t, snap, nil, 80, 24), repeat(keyDown, 40)...)
	assert.Contains(t, view(m), "ISSUES · none open")
}

// TestGitViewSeatsAPRByItsNumber (#278): an item "PR#n" puts its agent on
// PR n's row, and Enter there jumps to it.
func TestGitViewSeatsAPRByItsNumber(t *testing.T) {
	t.Parallel()
	snap := fixture(t, "full")
	snap.Groups[0].Agents[0].Item = "PR#884 review"
	f := &namesFocuser{}
	m := gitModel(t, snap, f, 120, 40)
	assert.Contains(t, gitRowOf(view(m), "#884"), snap.Groups[0].Agents[0].Name)
	m, _ = press(t, m, repeat(keyDown, 2)...)
	_, cmd := press(t, m, keyEnter)
	require.NotNil(t, cmd, "PR 884 has a seat")
	cmd()
	assert.Equal(t, []string{snap.Groups[0].Agents[0].Name}, f.got)
}

// TestGitViewDraftKeepsItsCIMark (#278): a draft says "draft" for its merge
// state and never shows a ✓, but a failed, pending or unread check keeps
// its mark at every width (README, A29).
func TestGitViewDraftKeepsItsCIMark(t *testing.T) {
	t.Parallel()
	snap := fixture(t, "full")
	p := *snap.Project
	p.PRs = []snapshot.PR{
		{Number: 901, CI: snapshot.CIFailure, Codex: snapshot.CodexApproved, Merge: snapshot.MergeClean, Title: "failed", Draft: true},
		{Number: 902, CI: snapshot.CIPending, Codex: snapshot.CodexPending, Merge: snapshot.MergeClean, Title: "pending", Draft: true},
		{Number: 903, CI: snapshot.CISuccess, Codex: snapshot.CodexApproved, Merge: snapshot.MergeClean, Title: "ready", Draft: true},
	}
	snap.Project = &p
	for _, w := range []int{80, 120} {
		out := view(gitModel(t, snap, nil, w, 40))
		for prefix, mark := range map[string]string{"#901": "✗", "#902": "⏳", "#903": "…"} {
			row := gitRowOf(out, prefix)
			assert.Contains(t, row, mark, "%s at %d", prefix, w)
			assert.Contains(t, row, "draft", "%s at %d", prefix, w)
			assert.NotContains(t, row, "✓", "%s at %d", prefix, w)
		}
	}
}

// TestGitViewSeatsNoExitedShell (#278): a shell whose agent exited keeps its
// item's token for a day; it is no seat, so Enter jumps to the live agent.
func TestGitViewSeatsNoExitedShell(t *testing.T) {
	t.Parallel()
	snap := fixture(t, "full")
	exited := snapshot.Agent{Name: "gone01", Item: "#868 coding", Shell: true, Unnamed: true}
	snap.Groups[0].Agents = append([]snapshot.Agent{exited}, snap.Groups[0].Agents...)
	f := &namesFocuser{}
	m := gitModel(t, snap, f, 120, 40)
	row := gitRowOf(view(m), "#882")
	assert.Contains(t, row, "codex")
	assert.NotContains(t, row, "gone01")
	m, _ = press(t, m, keyDown)
	_, cmd := press(t, m, keyEnter)
	require.NotNil(t, cmd, "PR 882 has a seat")
	cmd()
	assert.Equal(t, []string{"codex"}, f.got)
}

// TestGitViewKeepsANumberApartFromItsTitle (#278): a number that fills its
// cell keeps a space before what follows, so issue 10000 "123 fails" never
// reads as #10000123, and PR 10000 keeps a space before its mark.
func TestGitViewKeepsANumberApartFromItsTitle(t *testing.T) {
	t.Parallel()
	snap := fixture(t, "full")
	p := *snap.Project
	p.PRs = []snapshot.PR{{Number: 10000, CI: snapshot.CISuccess, Codex: snapshot.CodexApproved, Merge: snapshot.MergeClean, Title: "9 lives"}}
	p.IssueList = []snapshot.Issue{{Number: 10000, Title: "123 fails"}}
	snap.Project = &p
	for _, w := range []int{40, 80, 120} {
		seen := 0
		for _, l := range lines(view(gitModel(t, snap, nil, w, 16))) {
			if _, after, ok := strings.Cut(l, "#10000"); ok && !strings.Contains(l, "/") {
				seen++
				assert.True(t, strings.HasPrefix(after, " "), "a space after #10000 at %d: %q", w, l)
			}
		}
		assert.Equal(t, 2, seen, "the PR row and the issue row at %d", w)
	}
}

// TestGitViewReachesEveryLineOnShortScreens (#278): ↑ or ↓ at either end,
// or with no rows, scrolls past the rows, so every heading, state and "+n
// more" can be brought into view at any height, the shortest included.
func TestGitViewReachesEveryLineOnShortScreens(t *testing.T) {
	t.Parallel()
	count, zero := 129, 0
	many := snapshot.Project{GitHub: "acme/app", PRs: []snapshot.PR{}, Issues: &count}
	for n := 100; n >= 1; n-- {
		many.IssueList = append(many.IssueList, snapshot.Issue{Number: n, Title: "issue"})
	}
	prsOnly := snapshot.Project{GitHub: "acme/app", Issues: &zero}
	for n := 1; n <= 30; n++ {
		prsOnly.PRs = append(prsOnly.PRs, snapshot.PR{Number: n, CI: snapshot.CISuccess, Codex: snapshot.CodexPending, Merge: snapshot.MergeClean, Title: "pr"})
	}
	fourteen := 14
	noPRs := snapshot.Project{GitHub: "acme/app", Issues: &fourteen, IssueList: []snapshot.Issue{{Number: 2, Title: "a"}, {Number: 1, Title: "b"}}}
	for name, tc := range map[string]struct {
		p    snapshot.Project
		keys []tea.KeyPressMsg
		want string
	}{
		"past the last issue":   {p: many, keys: repeat(keyDown, 110), want: "+29 more on GitHub"},
		"past the last PR":      {p: prsOnly, keys: repeat(keyDown, 40), want: "ISSUES · none open"},
		"above the first issue": {p: noPRs, keys: repeat(keyUp, 10), want: "PULL REQUESTS · not reported"},
		"no rows at all":        {p: snapshot.Project{}, keys: repeat(keyDown, 10), want: "ISSUES · not reported"},
	} {
		for h := 9; h <= 12; h++ {
			snap := fixture(t, "full")
			p := tc.p
			snap.Project = &p
			m := gitModel(t, snap, nil, 80, h)
			seen := view(m)
			for _, k := range tc.keys {
				m, _ = press(t, m, k)
				seen += view(m)
			}
			assert.Contains(t, seen, tc.want, "%s at 80x%d", name, h)
		}
	}
}

// TestGitViewAMoveBringsTheSelectionBack (#278): after ↓ has scrolled past
// the last row, ↑ selects the row before it and shows it again.
func TestGitViewAMoveBringsTheSelectionBack(t *testing.T) {
	t.Parallel()
	zero := 0
	snap := fixture(t, "full")
	p := snapshot.Project{GitHub: "acme/app", Issues: &zero}
	for n := 1; n <= 30; n++ {
		p.PRs = append(p.PRs, snapshot.PR{Number: n, CI: snapshot.CISuccess, Codex: snapshot.CodexPending, Merge: snapshot.MergeClean, Title: "pr"})
	}
	snap.Project = &p
	m, _ := press(t, gitModel(t, snap, nil, 80, 9), repeat(keyDown, 40)...)
	require.NotContains(t, view(m), "▸#30", "scrolled past the last row")
	m, _ = press(t, m, keyUp)
	assert.Contains(t, view(m), "▸#29 ")
}

// Both sections have rows. The border and heading between them must be
// reachable even when the last issue brings its overflow line into view.
func TestGitViewWalksBothSections(t *testing.T) {
	t.Parallel()
	for _, n := range []int{1, 2} {
		snap := fixture(t, "full")
		p := snapshot.Project{Issues: new(n + 29)}
		want := []string{"ISSUES · " + strconv.Itoa(*p.Issues) + " open · updated first", "+29 more on GitHub"}
		for i := range n {
			p.PRs = append(p.PRs, snapshot.PR{Number: 501 + i})
			p.IssueList = append(p.IssueList, snapshot.Issue{Number: 701 + i})
			want = append(want, "▸#"+strconv.Itoa(501+i), "▸#"+strconv.Itoa(701+i))
		}
		snap.Project = &p
		for _, h := range []int{9, 10} {
			m := gitModel(t, snap, nil, 80, h)
			for _, key := range []tea.KeyPressMsg{keyDown, keyUp} {
				seen := view(m)
				for range 12 {
					m, _ = press(t, m, key)
					seen += view(m)
				}
				// Up from the tail can select the penultimate row directly.
				check := want
				if key.Code == tea.KeyUp {
					check = want[:len(want)-1]
				}
				assert.Greater(t, strings.Count(seen, "╰"), 2*13, "PR border as well as header and fixed bottom")
				for _, s := range check {
					assert.True(t, strings.Contains(seen, s), "80x%d %d rows per section %s missed %q", h, n, key.String(), s)
				}
			}
			assert.Contains(t, view(m), "PULL REQUESTS")
		}
	}
}

func TestGitViewReversesAtTheEdge(t *testing.T) {
	t.Parallel()
	for n := range 2 {
		snap := fixture(t, "full")
		snap.Project = &snapshot.Project{PRs: []snapshot.PR{{Number: 501}}[:n], Issues: new(0)}
		m := gitModel(t, snap, nil, 80, 9)
		m, _ = press(t, m, repeat(keyDown, 250)...)
		require.Contains(t, view(m), "ISSUES · none open")
		m, _ = press(t, m, keyUp)
		assert.NotContains(t, view(m), "ISSUES · none open")
		if n == 1 {
			assert.Contains(t, view(m), "▸#501")
		}
		m, _ = press(t, m, repeat(keyUp, 250)...)
		require.Contains(t, view(m), "PULL REQUESTS")
		m, _ = press(t, m, keyDown)
		assert.NotContains(t, view(m), "PULL REQUESTS")
	}
}

func TestGitViewClickResetsScroll(t *testing.T) {
	t.Parallel()
	snap := fixture(t, "full")
	p := snapshot.Project{Issues: new(35)}
	for n := 701; n <= 706; n++ {
		p.IssueList = append(p.IssueList, snapshot.Issue{Number: n})
	}
	snap.Project = &p
	m, _ := press(t, gitModel(t, snap, nil, 80, 13), repeat(keyDown, 6)...)
	for y, l := range lines(view(m)) {
		if strings.Contains(l, "#704") {
			m, _ = update(t, m, tea.MouseClickMsg{Button: tea.MouseLeft, X: 4, Y: y})
			break
		}
	}
	require.Equal(t, 3, m.Frame().Git.Selected)
	for _, s := range []string{"#701", "#702", "#703", "▸#704"} {
		assert.Contains(t, view(m), s)
	}

	// A click while scrolling between sections must clear a real offset.
	snap.Project = &snapshot.Project{PRs: []snapshot.PR{{Number: 501}}, IssueList: p.IssueList}
	m, _ = press(t, gitModel(t, snap, nil, 80, 11), keyDown)
	require.NotContains(t, view(m), "PULL REQUESTS")
	for y, l := range lines(view(m)) {
		if strings.Contains(l, "▸#501") {
			m, _ = update(t, m, tea.MouseClickMsg{Button: tea.MouseLeft, X: 4, Y: y})
			break
		}
	}
	assert.Contains(t, view(m), "PULL REQUESTS")
}
