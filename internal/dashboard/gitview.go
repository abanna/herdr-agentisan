package dashboard

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// GitFrame is the git view (#278) and its row, the PRs counted first.
type GitFrame struct {
	Open     bool
	Selected int
	Past     int // lines scrolled from the normal window for this selection
}

type gitRow struct {
	pr     bool
	n      int
	closes []int
}

func gitRows(p *snapshot.Project) []gitRow {
	var out []gitRow
	if p == nil {
		return nil
	}
	for _, pr := range p.PRs {
		out = append(out, gitRow{pr: true, n: pr.Number, closes: pr.Closes})
	}
	for _, is := range p.IssueList {
		out = append(out, gitRow{n: is.Number})
	}
	return out
}

// seats are the live agents (an exited one's shell keeps its item) whose item's first word names the row, or an issue a PR closes.
func seats(s *snapshot.Snapshot, r gitRow) []snapshot.Agent {
	names := []string{"#" + strconv.Itoa(r.n)}
	if r.pr {
		names = append(names, "PR#"+strconv.Itoa(r.n))
	}
	for _, c := range r.closes {
		names = append(names, "#"+strconv.Itoa(c))
	}
	var all, out []snapshot.Agent
	if s.Boss != nil {
		all = append(all, s.Boss.Agent)
	}
	for _, g := range s.Groups {
		all = append(all, g.Agents...)
	}
	for _, a := range all {
		if f := strings.Fields(a.Item); !a.Shell && len(f) > 0 && slices.Contains(names, f[0]) {
			out = append(out, a)
		}
	}
	return out
}

func seatsText(as []snapshot.Agent) string {
	switch len(as) {
	case 0:
		return "–"
	case 1:
		return clean(as[0].Name)
	}
	return fmt.Sprintf("%s +%d", clean(as[0].Name), len(as)-1)
}

func gitSelected(f Frame) (gitRow, int, bool) {
	var rows []gitRow
	if f.Snapshot != nil {
		rows = gitRows(f.Snapshot.Project)
	}
	if len(rows) == 0 {
		return gitRow{}, 0, false
	}
	i := min(max(f.Git.Selected, 0), len(rows)-1)
	return rows[i], i, true
}

func gitLink(f Frame) string {
	r, _, ok := gitSelected(f)
	if !ok || f.Snapshot.Project.GitHub == "" {
		return ""
	}
	kind := "/issues/"
	if r.pr {
		kind = "/pull/"
	}
	return "https://github.com/" + f.Snapshot.Project.GitHub + kind + strconv.Itoa(r.n)
}

// planGit lays the git view out as the board's rows, each naming its gitRows index.
func planGit(l layout, f Frame, reverse bool) *boardView {
	v := &boardView{fixed: 1, back: span{x0: 1, x1: 1 + ansi.StringWidth(backButton), y: l.top, ok: l.avail > 0 && l.w >= 7}}
	p := f.Snapshot.Project
	if p == nil {
		p = &snapshot.Project{}
	}
	v.add(line{{" " + backButton + "  GIT" + sep + clean(cmp.Or(p.GitHub, "repo not reported")), boldStyle}}, -1)
	_, sel, _ := gitSelected(f)
	box := func(title []string, rows []line, first int, more []line) {
		v.add(boxTop(l.w, title...), -1)
		for i, r := range slices.Concat(rows, more) {
			idx := first + i
			if i >= len(rows) {
				idx = -1
			} else if idx == sel && reverse {
				reverseLine(r)
			}
			v.add(boardBox(r, l.w), idx)
		}
		v.add(line{{"╰" + strings.Repeat("─", max(0, l.w-2)) + "╯", dimStyle}}, -1)
	}
	w, rows := rowWidth(l.w), gitRows(p)
	prs := make([]line, 0, len(p.PRs))
	for i, pr := range p.PRs {
		prs = append(prs, gitPRRow(pr, seats(f.Snapshot, rows[i]), w))
	}
	box([]string{"PULL REQUESTS", counted(p.PRs != nil, len(p.PRs))}, prs, 0, nil)
	issues := make([]line, 0, len(p.IssueList))
	for i, is := range p.IssueList {
		labels := ""
		if w >= 100 {
			labels = strings.Join(is.Labels, ", ")
		}
		on := seats(f.Snapshot, rows[len(p.PRs)+i])
		issues = append(issues, gitTail(line{{"#" + strconv.Itoa(is.Number), plainStyle}}.pad(max(6, len(strconv.Itoa(is.Number))+2)), is.Title, labels, seatsText(on), w))
	}
	title, more := []string{"ISSUES"}, []line(nil)
	switch {
	case p.Issues != nil:
		title = append(title, counted(true, *p.Issues))
	case p.IssueList == nil:
		title = append(title, counted(false, 0))
	}
	switch {
	case len(p.IssueList) > 0:
		title = append(title, "updated first")
	case p.Issues != nil && *p.Issues > 0:
		title = append(title, "not listed")
	}
	if p.Issues != nil && len(p.IssueList) > 0 && *p.Issues > len(p.IssueList) {
		more = []line{{{fmt.Sprintf("+%d more on GitHub", *p.Issues-len(p.IssueList)), dimStyle}}}
	}
	box(title, issues, len(p.PRs), more)
	v.room = max(0, l.avail-2)
	if i := slices.Index(v.posts, sel); i >= 0 && v.room > 0 {
		if sel == len(rows)-1 { // the last row brings what follows it into view, keeping itself
			i = min(len(v.rows)-2, i+v.room-1)
		}
		v.offset = max(0, i-v.fixed-v.room+1)
	}
	v.scrollMax = max(0, len(v.rows)-v.fixed-v.room-1)
	v.offset = min(max(0, v.offset+f.Git.Past), v.scrollMax)
	return v
}

// counted never counts not reported as none (snapshot.Project, A29).
func counted(reported bool, n int) string {
	switch {
	case !reported:
		return "not reported"
	case n == 0:
		return "none open"
	}
	return strconv.Itoa(n) + " open"
}

// boxTop titles a box with the parts that fit whole: a count is never cut.
func boxTop(w int, parts ...string) line {
	title := parts[0]
	for _, p := range parts[1:] {
		if ansi.StringWidth(title+sep+p) > w-5 {
			break
		}
		title += sep + p
	}
	return line{{"╭─ " + title + " " + strings.Repeat("─", max(0, w-5-ansi.StringWidth(title))) + "╮", dimStyle}}
}

// gitPRRow drops CI and Codex below 100 cells; a draft shows "draft" and its CI's mark, never a ✓.
func gitPRRow(pr snapshot.PR, on []snapshot.Agent, w int) line {
	mark, merge := prMark(pr), mergeWord(pr.Merge)
	if pr.Draft && mark.text == "✓" {
		mark = seg{"…", dimStyle}
	}
	if pr.Draft {
		merge = seg{"draft", dimStyle}
	}
	cells := slices.Concat(line{{"#" + strconv.Itoa(pr.Number), plainStyle}}.pad(max(6, len(strconv.Itoa(pr.Number))+2)), line{mark}.truncate(2).pad(3))
	if w >= 100 {
		cells = slices.Concat(cells, line{{string(pr.CI), dimStyle}}.pad(9), line{{string(pr.Codex), dimStyle}}.pad(10))
	}
	closes := "–"
	if len(pr.Closes) > 0 {
		closes = "#" + strconv.Itoa(pr.Closes[0])
	}
	return gitTail(slices.Concat(cells, line{merge}.truncate(8).pad(9)), pr.Title, closes, seatsText(on), w)
}

// gitTail ends a row: the title in what is left, then mid and who.
func gitTail(head line, title, mid, who string, w int) line {
	midW, whoW := 7, 12
	if w >= 100 {
		midW, whoW = 13, 22
	}
	titleW := max(1, w-head.width()-midW-whoW-4)
	gap := line{{"  ", plainStyle}}
	return slices.Concat(head, line{{clean(title), plainStyle}}.truncate(titleW).pad(titleW), gap,
		line{{clean(mid), dimStyle}}.truncate(midW).pad(midW), gap, line{{who, plainStyle}}.truncate(whoW)).truncate(w)
}

// gitKey is a key while the git view is open.
func (m Model) gitKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	f := m.Frame()
	r, i, ok := gitSelected(f)
	switch k := msg.String(); k {
	case "g", keyEsc, keyLeft:
		m.git.Open = m.help && k == keyEsc
		m.help = false
	case "q", keyQuit:
		return m, tea.Quit
	case "?":
		m.help = !m.help
	case "b":
		m.git.Open = false
		return m, m.openBoard()
	case "/":
		m.git.Open = false
		m.closeGroup()
		m.startSearch()
	case keyUp, keyDown:
		step := 1
		if k == keyUp {
			step = -1
		}
		f.Git.Past = 0 // plan the base offset before applying the scroll displacement
		v := plan(f, m.Width(), m.Height(), false).board
		if v == nil {
			break
		}
		offset := min(max(0, v.offset+m.git.Past), v.scrollMax)
		top, next := v.fixed+offset, slices.Index(v.posts, i+step)
		// The title at index zero and every other non-row have post -1.
		hasNext := ok && next > 0
		adjacent := next == slices.Index(v.posts, i)+step
		switch {
		case hasNext && (adjacent || next >= top-1 && next <= top+v.room):
			m.git.Selected, m.git.Past = i+step, 0
		case ok && !hasNext && step*m.git.Past < 0: // reverse toward the selected end row
			m.git.Past = 0
		default: // walk through the gap between sections or past an end
			m.git.Past = min(max(0, offset+step), v.scrollMax) - v.offset
		}
	case keyEnter:
		if !ok {
			break
		}
		if on := seats(m.snap, r); len(on) > 0 {
			return m, m.focusOn(on[0])
		}
	}
	return m, nil
}
