package dashboard

import (
	"errors"
	"fmt"
	"image/color"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/charmbracelet/x/ansi"

	"github.com/abanna/herdr-agentisan/internal/snapshot"
)

// Row geometry, in terminal cells.
const (
	// barCells and pctCells make up an agent's ctx column: "▓▓▓░░  38%".
	barCells = 5
	pctCells = 4
	ctxCells = barCells + 1 + pctCells
	// bossBarCells is the boss line's wider ctx bar.
	bossBarCells = 8
	// modelCells is the widest model ShortModel returns: a gpt- model's word
	// and version, such as sol6.1. The agent a row draws in a model's place
	// is cut to it too (A68).
	modelCells = 6
	// wordCells is the widest model ShortModel names by its first word.
	wordCells = 4
	// nameCap and itemCap bound the name and item columns; longer text is
	// cut with "…".
	nameCap = 16
	itemCap = 14
	// stageMin is the narrowest the stage column gets before it drops.
	stageMin = 8
	// colGap separates two columns.
	colGap = 2
	// bossItemCap and bossStageCap bound the boss line's free text, so a
	// long stage cannot push the boss's ctx off the line.
	bossItemCap  = 24
	bossStageCap = 32
	// bossModelCells bounds the boss line's model (#280).
	bossModelCells = 16
)

// The smallest heading fits a glyph gutter, Worker, and Ctx.
const headingMinWidth = 2 + len("Worker") + colGap + ctxCells

// Header geometry.
const (
	// boxedHeight is the shortest terminal whose header is a box with a
	// blank line under it: four lines of box, the gap, three lines of
	// groups and the footer. Shorter, the header is two bare lines. A boss
	// adds a third line to the box from two lines more (#280).
	boxedHeight = 9
	// boxedTop is the first line of the groups under the boxed header.
	boxedTop = 5
	// btopButton is the header's btop button.
	btopButton = "[ btop ]"
	// btopMinText is the narrowest the project line gets beside the button;
	// narrower, the button is not drawn.
	btopMinText = 10
)

const (
	// sep separates the parts of a line.
	sep     = " · "
	waiting = "waiting for the daemon…"
	noTeam  = "no agents in this team"
	// noTeamHere is the body in a workspace that is no team's (ADR-001
	// A24), and noTeamToShow the body for every other place with no team
	// to show; the footer says why.
	noTeamHere   = "no team in this workspace"
	noTeamToShow = "no team to show"
	noAgents     = "no agents"
	noBoss       = "not running"
)

// Options tune the renderer. The zero value renders with DefaultThresholds
// and TrueColor, leaving it to bubbletea to downsample for the terminal.
type Options struct {
	// Thresholds colour ctx. The zero value means DefaultThresholds.
	Thresholds Thresholds
	// Profile is the colour profile the frame is written for. NoTTY strips
	// colour and attributes alike, which is what golden frames want; ASCII
	// keeps attributes. Both use a selection pointer. Unknown means TrueColor.
	Profile colorprofile.Profile
	// LightBackground selects the TrueColor palette for a light terminal background.
	LightBackground bool
}

func (o Options) thresholds() Thresholds {
	if o.Thresholds == (Thresholds{}) {
		return DefaultThresholds()
	}
	return o.Thresholds
}

// Selection addresses one agent: its group's index in the snapshot, whose
// order the dashboard keeps (the daemon orders the groups), and the agent's
// index within the group. Title addresses the group's title instead (#279).
type Selection struct {
	Group int
	Agent int
	Title bool
}

// Frame is everything one frame draws. Render is a pure function of a Frame
// and the terminal's size.
type Frame struct {
	// Snapshot is nil until the first snapshot arrives.
	Snapshot  *snapshot.Snapshot
	Selection Selection
	// Scroll is the first line of the groups the previous frame showed, or
	// of the boxes in a group's view. They stay there unless the selection
	// would leave the screen, so the view does not jump while the selection
	// moves within it. The model keeps the value Render settles on (see
	// Model).
	Scroll int
	// Now is the clock: drawn in the header (HH:MM, in Now's location) and
	// the end of every stage time and of the boss's runtime.
	Now time.Time
	// Help draws the key help over the groups.
	Help bool
	// Btop draws the [ btop ] button and its hint: herdr can open btop.
	Btop bool
	// Note is a standing footer note, such as why focus is off.
	Note string
	// NoTeam is why there is no team where the dashboard runs, nil while
	// there is one: with no Snapshot, the body says so instead of waiting
	// for the daemon, "no team in this workspace" for ErrNotATeamsWorkspace.
	NoTeam error
	// Errors are shown in the footer, first to last. Nil entries are skipped.
	Errors []error
	// Search is set while a query is typed: the footer leads with Query, and
	// a Snapshot with no groups left reads "no matches". Snapshot is already
	// narrowed by the query (Filter).
	Search bool
	// Query is the search query as typed.
	Query string
	// Group names the group whose view is open (ADR-001 A37); "" is the
	// overview. A name no group of Snapshot has, or a query being typed,
	// draws the overview.
	Group string
	// Board is the open board panel, replacing the agent rows.
	Board BoardFrame
	// Git is the git view (#278), replacing the agent rows as the board does.
	Git GitFrame
}

// Render draws f for a w x h terminal: exactly h lines, none wider than w,
// none ending in spaces. A size of zero or less draws nothing.
//
// The header is a box across the terminal, then one blank line; under it
// the groups stack, each a box as tall as its agents with one line per
// agent; the footer is the last line. The groups scroll when they are taller
// than the space between.
func Render(f Frame, w, h int, opts Options) string {
	if w <= 0 || h <= 0 {
		return ""
	}
	th := opts.thresholds()
	selection := selectionBar
	var style func(lipgloss.Style) lipgloss.Style
	light := false
	switch opts.Profile {
	case colorprofile.ANSI, colorprofile.ANSI256:
		selection, style = selectionReverse, ansiStyle
	case colorprofile.ASCII, colorprofile.NoTTY:
		selection = selectionMark
	default:
		light = opts.LightBackground
		if light {
			style = lightStyle
		}
	}
	l := plan(f, w, h, selection == selectionReverse)

	canvas := make([]line, h)
	l.drawHeader(canvas, f, th, light)
	switch {
	case l.avail == 0:
	case l.board != nil && f.Git.Open && !f.Board.Open:
		_, sel, _ := gitSelected(f)
		l.drawBoard(canvas, sel, selection)
	case l.board != nil:
		l.drawBoard(canvas, f.Board.Selected, selection)
	case f.Snapshot == nil && f.NoTeam != nil:
		body := noTeamToShow
		if errors.Is(f.NoTeam, ErrNotATeamsWorkspace) {
			body = noTeamHere
		}
		canvas[l.top] = line{{" ", plainStyle}, {body, dimStyle}}
	case f.Snapshot == nil:
		canvas[l.top] = line{{" ", plainStyle}, {waiting, dimStyle}}
	case len(l.groups) == 0 && f.Search && strings.TrimSpace(f.Query) != "":
		canvas[l.top] = line{{" ", plainStyle}, {noMatches, dimStyle}}
	case len(l.groups) == 0:
		canvas[l.top] = line{{" ", plainStyle}, {noTeam, dimStyle}}
	case l.view != nil:
		l.drawView(canvas, th, selection)
	default:
		for i := range l.avail {
			if l.offset+i >= len(l.rows) {
				break
			}
			canvas[l.top+i] = l.drawRow(l.rows[l.offset+i], th, selection)
		}
	}
	if l.footer >= 0 {
		canvas[l.footer] = footer(f, l)
	}
	if f.Help {
		overlayHelp(canvas, l, f.Btop)
	}

	var b strings.Builder
	for i, ln := range canvas {
		if i > 0 {
			b.WriteByte('\n')
		}
		// The last word on width: at a few columns a box's corners alone
		// are wider than the terminal, and nothing may spill past it.
		if ln.width() > w {
			ln = ln.cut(0, w)
		}
		b.WriteString(ln.trimRight().render(style))
	}
	return downsample(b.String(), opts.Profile)
}

// downsample rewrites a TrueColor frame for profile p.
func downsample(s string, p colorprofile.Profile) string {
	if p == colorprofile.TrueColor || p == colorprofile.Unknown {
		return s
	}
	var b strings.Builder
	w := &colorprofile.Writer{Forward: &b, Profile: p}
	// A strings.Builder never fails a write.
	_, _ = w.WriteString(s)
	return b.String()
}

// rowKind is what one line of the groups is.
type rowKind int

const (
	rowTop     rowKind = iota // a box's top border, with the group's title
	rowDesc                   // the group's description
	rowHeading                // the group's column labels
	rowAgent                  // one agent
	rowEmpty                  // "no agents"
	rowBottom                 // a box's bottom border
)

// row is one line of the stacked groups.
type row struct {
	kind  rowKind
	group int // index into layout.groups
	agent int // for rowAgent
}

// span is a run of cells on one line, [x0, x1).
type span struct {
	x0, x1, y int
	ok        bool
}

// layout is where everything goes. Render draws it; a click is mapped back
// through it, so drawing and hit-testing can never disagree.
type layout struct {
	w, h   int
	groups []snapshot.Group // the snapshot's, in its order
	// boxed is the header in a box with a blank line under it; otherwise
	// its lines are bare. line1 and line2 are where they are drawn, -1 for
	// a line that is not; usage is the boss's third, only in a box.
	boxed        bool
	line1, line2 int
	usage        bool
	weekly       bool
	top, avail   int // the groups are drawn on lines [top, top+avail)
	footer       int // -1 when there is none
	rows         []row
	offset       int // the first row drawn
	sel          Selection
	selOK        bool
	title        bool // sel is a group's title
	cols         columns
	now          time.Time
	btop         span
	// badge is the board's unread badge on the header's first line (A60),
	// "" when nothing is unread.
	badge string
	// view is the open group's view, nil on the overview. offset is then
	// its first line.
	view  *groupView
	board *boardView
}

// plan lays f out on a w x h terminal. The header gives way as h shrinks:
// a box and a gap from boxedHeight lines, two bare lines from 4, one line at
// 3 and 2 (with the footer), and the project line alone at 1.
func plan(f Frame, w, h int, reverseBoard bool) layout {
	l := layout{w: w, h: h, line1: -1, line2: -1, footer: -1, now: f.Now}
	if w <= 0 || h <= 0 {
		return l
	}
	switch {
	case h >= boxedHeight:
		l.boxed, l.line1, l.line2, l.top = true, 1, 2, boxedTop
		if h > boxedHeight+1 && f.Snapshot != nil && f.Snapshot.Boss != nil {
			l.usage, l.top = true, boxedTop+1
		}
		if h >= boxedHeight+4 && f.Snapshot != nil && f.Snapshot.Weekly != nil {
			l.weekly, l.top = true, l.top+2
		}
	case h >= 4:
		l.line1, l.line2, l.top = 0, 1, 2
	default:
		l.line1, l.top = 0, 1
	}
	footerLines := 0
	if h > 1 {
		l.footer, footerLines = h-1, 1
	}
	l.avail = max(0, h-l.top-footerLines)
	if f.Snapshot != nil {
		l.badge = boardBadge(f.Snapshot.Project)
	}
	if f.Btop {
		l.btop = l.btopSpan()
	}
	if f.Board.Open {
		l.board = planBoard(l, f.Board, reverseBoard)
		return l
	}
	if f.Snapshot == nil {
		return l
	}
	if f.Git.Open {
		l.board = planGit(l, f, reverseBoard)
		return l
	}

	l.groups = f.Snapshot.Groups
	l.sel, l.selOK, l.title = f.Selection, validSelection(l.groups, f.Selection), onTitle(l.groups, f.Selection)
	if g := groupIndex(l.groups, f.Group); f.Group != "" && !f.Search && g >= 0 {
		l.view = planView(l, g, f.Scroll)
		l.offset = l.view.offset
		return l
	}
	inner := rowWidth(w)
	l.cols = planColumns(l.groups, f.Now, inner)
	// Four rows fit a group title, description, heading, and agent.
	headings := l.avail >= 4 && inner >= headingMinWidth
	selRow, groupTop, groupBottom := -1, 0, 0
	for g, grp := range l.groups {
		top := len(l.rows)
		if l.title && l.sel.Group == g {
			selRow, groupTop = top, top
		}
		l.rows = append(l.rows, row{kind: rowTop, group: g})
		if grp.Description != "" {
			l.rows = append(l.rows, row{kind: rowDesc, group: g})
		}
		if len(grp.Agents) == 0 {
			l.rows = append(l.rows, row{kind: rowEmpty, group: g})
		} else if headings {
			l.rows = append(l.rows, row{kind: rowHeading, group: g})
		}
		for a := range grp.Agents {
			if l.selOK && l.sel == (Selection{Group: g, Agent: a}) {
				selRow, groupTop = len(l.rows), top
			}
			l.rows = append(l.rows, row{kind: rowAgent, group: g, agent: a})
		}
		l.rows = append(l.rows, row{kind: rowBottom, group: g})
		if (l.selOK || l.title) && l.sel.Group == g {
			groupBottom = len(l.rows) - 1
		}
	}
	l.offset = l.scroll(f.Scroll, selRow, groupTop, groupBottom)
	return l
}

// scroll is the first row to draw: prev, moved just far enough to show the
// selected row (sel, or -1 for none), with its group's title when it is the
// group's first agent and its bottom border when it is the last, and never
// past the end, so the last rows fill the view rather than blank lines.
func (l layout) scroll(prev, sel, groupTop, groupBottom int) int {
	end := max(0, len(l.rows)-l.avail)
	off := min(max(prev, 0), end)
	if sel < 0 || l.avail == 0 {
		return off
	}
	lo, hi := sel-l.avail+1, sel
	if l.sel.Agent == 0 {
		hi = max(lo, groupTop)
	}
	if l.sel.Agent == len(l.groups[l.sel.Group].Agents)-1 {
		lo = min(hi, groupBottom-l.avail+1)
	}
	off = min(max(off, lo), hi)
	// lo <= end always (sel is a row), so clamping to the end keeps the
	// selection in view.
	return min(max(off, 0), end)
}

// btopSpan is where the button goes: the right end of the header's first
// line, inside the box when there is one. It is not drawn when the project
// line beside it, and beside the board's badge when there is one, would be
// narrower than btopMinText: the button gives way before the badge (A60).
func (l layout) btopSpan() span {
	right := 1 // the bare lines' right margin
	if l.boxed {
		right = 2 // " │"
	}
	x1 := l.w - right
	x0 := x1 - ansi.StringWidth(btopButton)
	room := x0 - colGap - right
	if l.badge != "" {
		room -= ansi.StringWidth(l.badge) + colGap
	}
	if room < btopMinText {
		return span{}
	}
	return span{x0: x0, x1: x1, y: l.line1, ok: true}
}

// target is what a click landed on.
type target int

const (
	hitNothing target = iota
	hitAgent
	hitBtop
	hitBoard
	// hitGroup is a group's title on the overview; its Selection names the
	// group alone.
	hitGroup
	// hitBack is a group view's ◀ back.
	hitBack
)

// hit maps a cell to what is drawn there: an agent's row inside its box's
// borders, a group's title, the btop button, a group view's ◀ back or one
// of its boxes, or nothing.
func (l layout) hit(x, y int) (target, Selection) {
	if l.btop.ok && y == l.btop.y && x >= l.btop.x0 && x < l.btop.x1 {
		return hitBtop, Selection{}
	}
	if l.board != nil {
		return l.boardHit(x, y)
	}
	if l.view != nil {
		return l.view.hit(x, y)
	}
	if y < l.top || y >= l.top+l.avail || x < 0 || x > l.w-1 {
		return hitNothing, Selection{}
	}
	i := l.offset + y - l.top
	if i >= len(l.rows) {
		return hitNothing, Selection{}
	}
	switch r := l.rows[i]; {
	case r.kind == rowTop:
		return hitGroup, Selection{Group: r.group}
	case r.kind == rowAgent && x >= 1 && x <= l.w-2:
		return hitAgent, Selection{Group: r.group, Agent: r.agent}
	default:
		return hitNothing, Selection{}
	}
}

// outOfView counts the agents above and below what is drawn.
func (l layout) outOfView() (above, below int) {
	if l.view != nil {
		return l.view.outOfView()
	}
	for i, r := range l.rows {
		switch {
		case r.kind != rowAgent:
		case i < l.offset:
			above++
		case i >= l.offset+l.avail:
			below++
		}
	}
	return above, below
}

func validSelection(groups []snapshot.Group, s Selection) bool {
	return !s.Title && s.Group >= 0 && s.Group < len(groups) && s.Agent >= 0 && s.Agent < len(groups[s.Group].Agents)
}

// onTitle reports whether s is the title of one of groups.
func onTitle(groups []snapshot.Group, s Selection) bool {
	return s.Title && s.Group >= 0 && s.Group < len(groups)
}

// rowWidth is the text width inside a box: its borders and one cell of
// padding each side.
func rowWidth(w int) int {
	return max(0, w-4)
}

// boxed is body between a box's side borders, padded or cut to inner cells.
func boxed(body line, inner int, border lipgloss.Style) line {
	return slices.Concat(line{{"│ ", border}}, body.truncate(inner).pad(inner), line{{" │", border}})
}

// drawHeader draws the project line and the boss line, boxed or bare.
func (l layout) drawHeader(canvas []line, f Frame, th Thresholds, light bool) {
	var project *snapshot.Project
	if f.Snapshot != nil {
		project = f.Snapshot.Project
	}
	border := dimStyle
	accent := projectColour(project, light)
	if accent != nil {
		border = lipgloss.NewStyle().Foreground(accent)
	}
	margin := 1
	if l.boxed {
		margin = 2
	}
	text := max(0, l.w-2*margin)
	// What sits at the right of the first line, the board's badge and then
	// the button, starts at right; the project line has the rest but a gap.
	// The badge is never dropped for width: the PRs shorten first, then the
	// button gives way (btopSpan), then the project line is cut.
	var tail line
	right := l.w - margin
	if l.btop.ok {
		right, tail = l.btop.x0, line{{btopButton, buttonStyle}}
	}
	if l.badge != "" {
		if tail != nil {
			tail = append(line{{strings.Repeat(" ", colGap), plainStyle}}, tail...)
		}
		tail = append(line{{l.badge, badgeStyle}}, tail...)
		right = l.w - margin - tail.width()
	}
	oneW := text
	if tail != nil {
		oneW = max(0, right-colGap-margin)
	}
	one := projectLine(f.Snapshot, oneW, accent)
	if tail != nil {
		one = slices.Concat(one.pad(max(0, right-margin)), tail)
	}
	two := bossLine(f, text, th)

	if l.boxed {
		canvas[0] = line{{"╭" + strings.Repeat("─", max(0, l.w-2)) + "╮", border}}
		canvas[l.line1] = boxed(one, text, border)
		canvas[l.line2] = boxed(two, text, border)
		if l.usage {
			canvas[l.line2+1] = boxed(usageLine(f, text, l.weekly), text, border)
		}
		if l.weekly {
			canvas[l.top-4] = boxed(weekLine("Claude  ", f.Snapshot.Weekly["claude"], f.Now, text), text, border)
			canvas[l.top-3] = boxed(weekLine("Codex   ", f.Snapshot.Weekly["codex"], f.Now, text), text, border)
		}
		canvas[l.top-2] = line{{"╰" + strings.Repeat("─", max(0, l.w-2)) + "╯", border}}
		return
	}
	canvas[l.line1] = slices.Concat(line{{" ", plainStyle}}, one)
	if l.line2 >= 0 {
		canvas[l.line2] = slices.Concat(line{{" ", plainStyle}}, two)
	}
}

// badgeStyle is the board's unread badge: the note colour, in bold.
var badgeStyle = noteStyle.Bold(true)

// boardBadge is the unread badge the header and the tab bar show for p,
// "board 3", or "" when nothing is unread (A60).
func boardBadge(p *snapshot.Project) string {
	if p == nil || p.BoardUnread <= 0 {
		return ""
	}
	return "board " + strconv.Itoa(p.BoardUnread)
}

// projectColour preserves the configured hue. On light backgrounds it
// caps the channels proportionally so even a near-white accent stays legible.
func projectColour(p *snapshot.Project, light bool) color.Color {
	if p == nil || !snapshot.ValidColor(p.Color) {
		return nil
	}
	c := lipgloss.Color(p.Color)
	if light {
		r, g, b, _ := c.RGBA()
		const maxChannel = 0x68
		peak := max(r, g, b)
		if peak > maxChannel*0x101 {
			return lipgloss.Color(fmt.Sprintf("#%02x%02x%02x", r*maxChannel/peak, g*maxChannel/peak, b*maxChannel/peak))
		}
	}
	return c
}

// prDetail is how much of each PR the project line shows.
type prDetail int

const (
	prFull    prDetail = iota // "#886 ✓ clean": the mark and the merge state
	prCompact                 // "#886✓": the mark
	prCount                   // "PRs 5"
)

// projectLine is "agentisan · PRs #878 ⏳ blocked  #886 ✓ clean · issues 14
// · slots 2/2", at most width cells. The PRs give way first: to their
// compact form, then to a count. What the snapshot does not report is not
// shown, never shown as zero.
func projectLine(s *snapshot.Snapshot, width int, accent color.Color) line {
	if s == nil || width <= 0 {
		return nil
	}
	nameStyle := boldStyle
	if accent != nil {
		nameStyle = nameStyle.Foreground(accent)
	}
	name := line{{clean(s.Team), nameStyle}}
	p := s.Project
	if p == nil {
		return name.truncate(width)
	}
	var tail []line
	if p.Issues != nil {
		tail = append(tail, line{{"issues " + strconv.Itoa(*p.Issues), plainStyle}})
	}
	if sl := p.Slots; sl != nil {
		st := plainStyle
		if sl.Total > 0 && sl.Used >= sl.Total-sl.Held {
			st = noteStyle // no slot free
		}
		tail = append(tail, line{{slotsText(*sl), st}})
	}
	var out line
	for _, d := range []prDetail{prFull, prCompact, prCount} {
		parts := []line{name}
		if prs := prsLine(p.PRs, d); prs != nil {
			parts = append(parts, prs)
		}
		out = joinParts(append(parts, tail...))
		if out.width() <= width {
			break
		}
	}
	return out.truncate(width)
}

// prsLine is the PRs at detail d; nil when they are not reported.
func prsLine(prs []snapshot.PR, d prDetail) line {
	switch {
	case prs == nil:
		return nil
	case len(prs) == 0:
		return line{{"PRs none", plainStyle}}
	case d == prCount:
		return line{{"PRs " + strconv.Itoa(len(prs)), plainStyle}}
	}
	out := line{{"PRs ", plainStyle}}
	for i, pr := range prs {
		if i > 0 {
			gap := " "
			if d == prFull {
				gap = "  "
			}
			out = append(out, seg{gap, plainStyle})
		}
		num := "#" + strconv.Itoa(pr.Number)
		if d == prFull {
			num += " "
		}
		out = append(out, seg{num, plainStyle}, prMark(pr))
		if d == prFull {
			out = append(out, seg{" ", plainStyle}, mergeWord(pr.Merge))
		}
	}
	return out
}

// joinParts joins parts with sep.
func joinParts(parts []line) line {
	var out line
	for i, p := range parts {
		if i > 0 {
			out = append(out, seg{sep, dimStyle})
		}
		out = append(out, p...)
	}
	return out
}

// bossLine is "boss ▸ ◐ working · opus 4.1 · #867 release · review · ctx
// ▓▓░░░░░░ 23% · up 2h14m", with the clock at the right, width cells in all.
// The runtime gives way first, then a stale stage's age, the stage, the
// model (#280) and the item; the
// boss's state and ctx stay. The stage is coloured as a row's is. Watchers
// are not drawn: nothing counts them (ADR-001 A38).
func bossLine(f Frame, width int, th Thresholds) line {
	if width <= 0 {
		return nil
	}
	clock := seg{f.Now.Format("15:04"), dimStyle}
	left := bossParts(f, th)
	clockW := ansi.StringWidth(clock.text)
	room := width - clockW - colGap
	if room < 1 {
		return joinParts(left.keep(-1)).truncate(width)
	}
	body := joinParts(left.keep(-1))
	for drop := 0; body.width() > room && drop < len(bossDropOrder); drop++ {
		body = joinParts(left.keep(drop))
	}
	body = body.truncate(room)
	return slices.Concat(body, line{{strings.Repeat(" ", width-body.width()-clockW), plainStyle}, clock})
}

// bossPart names a part of the boss line that can give way.
type bossPart int

const (
	partFixed bossPart = iota // never dropped
	partItem
	partStage
	partRuntime
	partAge // a stale stage's age, which gives way before the stage
	partModel
)

// bossDropOrder is the order the boss line's parts give way. A stale stage's
// age goes before the stage, which then shows bare, dimmed as old stages are
// (ADR-001 A42), and drops where even that does not fit.
var bossDropOrder = []bossPart{partRuntime, partAge, partStage, partModel, partItem}

// piece is one part of the boss line and what kind of part it is. bare is
// the part once its age has given way, nil for a part with none.
type piece struct {
	kind bossPart
	l    line
	bare line
}

// parts are the boss line's parts, in order.
type parts []piece

// keep is the parts left once the first drop+1 of bossDropOrder have
// dropped; drop -1 keeps them all.
func (p parts) keep(drop int) []line {
	gone := bossDropOrder[:drop+1]
	var out []line
	for _, part := range p {
		switch {
		case slices.Contains(gone, part.kind):
			continue
		case part.bare != nil && slices.Contains(gone, partAge):
			out = append(out, part.bare)
		default:
			out = append(out, part.l)
		}
	}
	return out
}

func bossParts(f Frame, th Thresholds) parts {
	if f.Snapshot == nil {
		return nil
	}
	head := line{{"boss", boldStyle}, {" ▸ ", dimStyle}}
	b := f.Snapshot.Boss
	if b == nil {
		return parts{{kind: partFixed, l: append(head, seg{noBoss, dimStyle})}}
	}
	out := parts{{kind: partFixed, l: append(head, seg{StatusIcon(b.Status) + " " + statusLabel(b.Status), statusStyle(b.Status)})}}
	if model, st := bossModel(b.Agent); model != "" {
		out = append(out, piece{kind: partModel, l: line{{model, st}}.truncate(bossModelCells)})
	}
	if item := clean(b.Item); item != "" {
		out = append(out, piece{kind: partItem, l: line{{item, plainStyle}}.truncate(bossItemCap)})
	}
	if stage := clean(b.Stage); stage != "" {
		l := line{{stage, agentStageStyle(b.Agent)}}.truncate(bossStageCap)
		p := piece{kind: partStage, l: l}
		if b.StageStale {
			// The words say it is old, as a row's time column does, where
			// they fit.
			p.l, p.bare = slices.Concat(l, line{{" · " + stageTime(b.Agent, f.Now), staleStyle}}), l
		}
		out = append(out, p)
	}
	ctx := slices.Concat(line{{"ctx ", dimStyle}}, bar(b.Ctx, bossBarCells, th), line{{" ", plainStyle}, pct(b.Ctx, 0, th)})
	out = append(out, piece{kind: partFixed, l: ctx})
	if up := Elapsed(b.StartedAt, f.Now); up != "" {
		out = append(out, piece{kind: partRuntime, l: line{{"up " + up, plainStyle}}})
	}
	return out
}

// weekLine checks the frame clock too, since a failed fetch keeps the last snapshot.
func weekLine(label string, w snapshot.Week, now time.Time, width int) line {
	if !w.ResetsAt.After(now) {
		return line{{label + "–", dimStyle}}
	}
	balance := line{{label, dimStyle}, {strconv.Itoa(100-w.Used) + "%", limitStyle(w.Used)}, {" left this week", plainStyle}}
	age := ""
	if now.Sub(w.ReportedAt) >= 3*time.Minute {
		age = sep + "reported " + strings.TrimSuffix(Elapsed(&w.ReportedAt, now), "00m") + " ago"
	}
	reset := sep + "resets " + w.ResetsAt.In(now.Location()).Format("Jan 2, 3:04 pm")
	if balance.width()+ansi.StringWidth(reset+age) > width {
		reset = ""
	}
	return slices.Concat(balance, line{{reset + age, dimStyle}})
}

// usageLine is "effort high · mode auto · fast off · 5h 23% →18:00 · 7d 41%
// →Fri 09:00", the boss's third header line (#280): a dash for each value
// not reported, so nothing moves. The reset times give way first.
func usageLine(f Frame, width int, weekly bool) line {
	u := f.Snapshot.Boss.Usage
	if u == nil {
		u = &snapshot.Usage{}
	}
	fast := ""
	if u.Fast != nil {
		fast = "off"
		if *u.Fast {
			fast = "on"
		}
	}
	draw := func(resets bool) line {
		parts := []line{
			labelled("effort", clean(u.Effort)), labelled("mode", clean(f.Snapshot.Boss.Mode)), labelled("fast", fast),
			limitPart("5h", u.FiveHour, "15:04", resets, f.Now),
		}
		if !weekly {
			parts = append(parts, limitPart("7d", u.SevenDay, "Mon 15:04", resets, f.Now))
		}
		return joinParts(parts)
	}
	if l := draw(true); l.width() <= width {
		return l
	}
	return draw(false).truncate(width)
}

// labelled is "effort high", or "effort –" for a value not reported.
func labelled(label, value string) line {
	if value == "" {
		return line{{label + " –", dimStyle}}
	}
	return line{{label + " ", dimStyle}, {value, plainStyle}}
}

// limitPart is "5h 23% →18:00", its reset in now's location as layout writes
// it; a window that is not reported, or has reset, is a dash.
func limitPart(label string, w *snapshot.Limit, layout string, resets bool, now time.Time) line {
	if w == nil || !w.ResetsAt.After(now) {
		return labelled(label, "")
	}
	l := line{{label + " ", dimStyle}, {strconv.Itoa(w.Used) + "%", limitStyle(w.Used)}}
	if resets {
		l = append(l, seg{" →" + w.ResetsAt.In(now.Location()).Format(layout), dimStyle})
	}
	return l
}

// titleOrder is the order a group's title counts its statuses.
var titleOrder = []snapshot.Status{
	snapshot.StatusDone, snapshot.StatusWorking, snapshot.StatusIdle,
	snapshot.StatusBlocked, snapshot.StatusReady, snapshot.StatusUnknown,
}

// groupTitle is "CODERS · 9 ✔1 ◐4 ●2 ⚠1 ▸1": the name, the agent count,
// each status some agent has, and then the plain shells, each counted with
// the glyph its row draws.
func groupTitle(g snapshot.Group) line {
	out := line{{strings.ToUpper(clean(g.Name)), boldStyle}, {sep + strconv.Itoa(len(g.Agents)), plainStyle}}
	counts, shells := statusCounts(g.Agents)
	for _, st := range titleOrder {
		if c := counts[st]; c > 0 {
			out = append(out, seg{" ", plainStyle}, seg{StatusIcon(st) + strconv.Itoa(c), statusStyle(st)})
		}
	}
	if shells > 0 {
		out = append(out, seg{" ", plainStyle}, seg{shellIcon + strconv.Itoa(shells), statusStyle(snapshot.StatusUnknown)})
	}
	return out
}

// statusCounts counts agents by status, and the plain shells apart from
// them; an invalid status counts as unknown.
func statusCounts(agents []snapshot.Agent) (counts map[snapshot.Status]int, shells int) {
	counts = map[snapshot.Status]int{}
	for _, a := range agents {
		if isShell(a) {
			shells++
			continue
		}
		st := a.Status
		if !st.Valid() {
			st = snapshot.StatusUnknown
		}
		counts[st]++
	}
	return counts, shells
}

// borderStyle is a group's box: red when an agent in it is blocked, the
// accent when it holds the selection, dim otherwise.
func (l layout) borderStyle(g int) lipgloss.Style {
	counts, _ := statusCounts(l.groups[g].Agents)
	switch {
	case counts[snapshot.StatusBlocked] > 0:
		return errorStyle
	case (l.selOK || l.title) && l.sel.Group == g:
		return accentStyle
	default:
		return dimStyle
	}
}

// drawRow draws one line of the groups, w cells wide.
func (l layout) drawRow(r row, th Thresholds, selection selectionMode) line {
	g := l.groups[r.group]
	border := l.borderStyle(r.group)
	inner := rowWidth(l.w)
	switch r.kind {
	case rowTop:
		between, lead := max(0, l.w-2), "─ "
		if l.title && l.sel.Group == r.group {
			lead = selectionPointer + " "
		}
		title := slices.Concat(line{{lead, border}}, groupTitle(g), line{{" ", border}}).truncate(between)
		return slices.Concat(line{{"╭", border}}, title, line{{strings.Repeat("─", max(0, between-title.width())) + "╮", border}})
	case rowBottom:
		return line{{"╰" + strings.Repeat("─", max(0, l.w-2)) + "╯", border}}
	case rowDesc:
		return boxed(line{{clean(g.Description), dimStyle}}, inner, border)
	case rowHeading:
		return boxed(l.cols.heading(inner), inner, border)
	case rowEmpty:
		return boxed(line{{noAgents, dimStyle}}, inner, border)
	default:
		body := l.cols.row(g.Agents[r.agent], l.now, th).truncate(inner).pad(inner)
		if l.selOK && l.sel == (Selection{Group: r.group, Agent: r.agent}) {
			if selection != selectionReverse {
				return selectBox(boxed(body, inner, border), selection == selectionBar, true)
			}
			reverseLine(body)
		}
		return boxed(body, inner, border)
	}
}

// column is one of an agent row's optional columns. Glyph, name and ctx are
// always drawn.
type column int

const (
	colState column = iota
	colModel
	colItem
	colStage
	colTime
	numColumns
)

// dropOrder is the order the optional columns give way as the terminal
// narrows: from the row's right edge leftwards, then, past ctx, which
// stays, the model and the state.
var dropOrder = []column{colTime, colStage, colItem, colModel, colState}

// columns are the widths of an agent row's columns, shared by every row of
// every group so the columns align from box to box. A width of zero is a
// column not drawn: dropped, or empty in every row.
type columns struct {
	name  int
	width [numColumns]int
}

// need is the row width the columns take, the stage at its narrowest.
func (c columns) need() int {
	n := 2 + c.name + colGap + ctxCells // glyph, space, name, ctx
	for col, w := range c.width {
		if w == 0 {
			continue
		}
		if column(col) == colStage {
			w = stageMin
		}
		n += colGap + w
	}
	return n
}

// planColumns sizes the columns to the widest value in each, within its cap,
// then drops columns in dropOrder until the row fits inner cells, then cuts
// the name. The stage takes whatever width is left.
func planColumns(groups []snapshot.Group, now time.Time, inner int) columns {
	var c columns
	stage := false
	for _, g := range groups {
		for _, a := range g.Agents {
			c.name = max(c.name, ansi.StringWidth(clean(a.Name)))
			c.width[colState] = max(c.width[colState], ansi.StringWidth(rowLabel(a)))
			label, _ := modelLabel(a)
			c.width[colModel] = max(c.width[colModel], ansi.StringWidth(label))
			c.width[colItem] = max(c.width[colItem], ansi.StringWidth(clean(a.Item)))
			c.width[colTime] = max(c.width[colTime], ansi.StringWidth(stageTime(a, now)))
			stage = stage || clean(a.Stage) != ""
		}
	}
	c.name = min(max(c.name, 1), nameCap)
	c.width[colItem] = min(c.width[colItem], itemCap)
	if stage {
		c.width[colStage] = stageMin
	}
	for _, col := range dropOrder {
		if c.need() <= inner {
			break
		}
		c.width[col] = 0
	}
	if over := c.need() - inner; over > 0 {
		c.name = max(1, c.name-over)
	}
	if inner >= headingMinWidth {
		// Reserve space for Worker only from spare cells. Keep all
		// columns that fitted with names at their natural width.
		const workerCells = len("Worker") - 1 // one cell of the gap
		c.name += min(max(0, workerCells-c.name), max(0, inner-c.need()))
	}
	if c.width[colStage] > 0 {
		c.width[colStage] = stageMin + max(0, inner-c.need())
	}
	return c
}

// heading starts each label at its column's text. Worker, Status and Model
// may use one cell of their following gap to fit, without widening the
// columns or changing which ones drop. Age aligns to the right like the values.
func (c columns) heading(inner int) line {
	fields := [...]struct {
		title, short string
		width, extra int
	}{
		{"Worker", "ID", c.name, 1},
		{"Status", "State", c.width[colState], 1},
		{"Model", "AI", c.width[colModel], 1},
		{"Ctx", "", ctxCells, 0},
		{"Item", "ID", c.width[colItem], 0},
		{"Stage", "", c.width[colStage], 0},
	}
	var out line
	x := 2 // leave the row's status glyph and its space empty
	for _, f := range fields {
		if f.width == 0 {
			continue
		}
		room := min(f.width+f.extra, inner-x)
		title := f.title
		if len(title) > room && f.short != "" {
			title = f.short
		}
		out = append(out.pad(x), seg{ansi.Truncate(title, room, ""), boldStyle})
		x += f.width + colGap
	}
	if age := c.width[colTime]; age > 0 {
		const title = "Age"
		out = append(out.pad(x+age-len(title)), seg{title, boldStyle})
	}
	return out
}

// row is one agent's line: "◐ pee04  working  opus  ▓▓▓░░  61%  NERD-5255
// go-review  3m", each column cut with "…" to its width. The stage is
// coloured by what the whole of it says (stageStyle), so a cut stage keeps
// its colour, unless it is stale: then it and its time are staleStyle.
func (c columns) row(a snapshot.Agent, now time.Time, th Thresholds) line {
	gap := seg{strings.Repeat(" ", colGap), plainStyle}
	out := slices.Concat(line{{rowIcon(a), statusStyle(a.Status)}, {" ", plainStyle}}, cell(clean(a.Name), boldStyle, c.name))
	if w := c.width[colState]; w > 0 {
		out = slices.Concat(out, line{gap}, cell(rowLabel(a), statusStyle(a.Status), w))
	}
	if w := c.width[colModel]; w > 0 {
		label, st := modelLabel(a)
		out = slices.Concat(out, line{gap}, cell(label, st, w))
	}
	out = slices.Concat(out, line{gap}, bar(a.Ctx, barCells, th), line{{" ", plainStyle}, pct(a.Ctx, pctCells, th)})
	if w := c.width[colItem]; w > 0 {
		out = slices.Concat(out, line{gap}, cell(clean(a.Item), plainStyle, w))
	}
	if w := c.width[colStage]; w > 0 {
		out = slices.Concat(out, line{gap}, c.stageCell(a, now, w))
	}
	if w := c.width[colTime]; w > 0 {
		st := dimStyle
		if a.StageStale {
			st = staleStyle
		}
		out = slices.Concat(out, line{gap, {padLeft(stageTime(a, now), w), st}})
	}
	return out
}

// stageCell is a row's stage cut to w cells. A stale stage whose time
// column has dropped carries the words in the cell instead, so they still
// say it is old where the style does not show (A42): " · 3h05m ago", or
// " · stale" when that leaves too little of the stage, kept whole while the
// stage is cut to at least three cells and "…"; with no room for that, the
// time alone, or staleWord.
func (c columns) stageCell(a snapshot.Agent, now time.Time, w int) line {
	stage := clean(a.Stage)
	if !a.StageStale || c.width[colTime] > 0 {
		return cell(stage, agentStageStyle(a), w)
	}
	when := stageTime(a, now)
	for _, suffix := range []string{" · " + when, " · " + staleWord} {
		if room := w - ansi.StringWidth(suffix); room >= 4 {
			return slices.Concat(line{{stage, staleStyle}}.truncate(room), line{{suffix, staleStyle}}).pad(w)
		}
	}
	if ansi.StringWidth(when) > w {
		when = staleWord
	}
	return cell(when, staleStyle, w)
}

// staleWord stands for a stale stage's age when its stage_at is not known,
// as on a pane whose agent is gone and no report gave a time (A42).
const staleWord = "stale"

// stageTime is a row's time column (ADR-001 A42): how long a current stage
// has been held, "12m", or how long ago a stale one was reported, "3h05m
// ago", or "stale" when that is not known. The words say it alone, since
// not every terminal draws staleStyle.
func stageTime(a snapshot.Agent, now time.Time) string {
	if !a.StageStale {
		return Elapsed(a.StageStartedAt, now)
	}
	if e := Elapsed(a.StageAt, now); e != "" {
		return e + " ago"
	}
	return staleWord
}

// cell is text cut to w cells, ending in "…" when cut, then padded to w.
func cell(text string, st lipgloss.Style, w int) line {
	return line{{text, st}}.truncate(w).pad(w)
}

// Elapsed is the time from from to now as one short token: "12m", "1h05m",
// "3d04h", or ">99d" from 100 days. It is empty when from is nil or after
// now: a clock ahead of the frame's has spent no time in the stage yet.
func Elapsed(from *time.Time, now time.Time) string {
	if from == nil || from.After(now) {
		return ""
	}
	const day = 24 * time.Hour
	d := now.Sub(*from) // saturates, never wraps, for times centuries apart
	switch {
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < day:
		return fmt.Sprintf("%dh%02dm", d/time.Hour, d%time.Hour/time.Minute)
	case d < 100*day:
		return fmt.Sprintf("%dd%02dh", d/day, d%day/time.Hour)
	default:
		return ">99d"
	}
}

// bar is a ctx gauge, cells wide, coloured by th. A missing ctx is an empty
// gauge.
func bar(ctx *int, cells int, th Thresholds) line {
	if ctx == nil {
		return line{{strings.Repeat("░", cells), dimStyle}}
	}
	v := min(max(*ctx, 0), snapshot.MaxCtx)
	filled := (v*cells + snapshot.MaxCtx/2) / snapshot.MaxCtx
	var l line
	if filled > 0 {
		l = append(l, seg{strings.Repeat("▓", filled), lipgloss.NewStyle().Foreground(th.colour(v))})
	}
	if filled < cells {
		l = append(l, seg{strings.Repeat("░", cells-filled), dimStyle})
	}
	return l
}

// pct is ctx as "38%", right-aligned in width cells; "--" when missing.
func pct(ctx *int, width int, th Thresholds) seg {
	if ctx == nil {
		return seg{padLeft("--", width), dimStyle}
	}
	return seg{padLeft(strconv.Itoa(*ctx)+"%", width), lipgloss.NewStyle().Foreground(th.colour(*ctx))}
}

func padLeft(s string, width int) string {
	return strings.Repeat(" ", max(0, width-ansi.StringWidth(s))) + s
}

// footer is footerParts on one line, and at its right the count of agents
// out of view when the groups scroll.
func footer(f Frame, l layout) line {
	left := line{{" ", plainStyle}}
	for _, s := range footerParts(f, l.view != nil) {
		if len(left) > 1 {
			left = append(left, seg{sep, dimStyle})
		}
		left = append(left, s)
	}
	above, below := l.outOfView()
	var marks []string
	if above > 0 {
		marks = append(marks, "↑"+strconv.Itoa(above))
	}
	if below > 0 {
		marks = append(marks, "↓"+strconv.Itoa(below))
	}
	mark := strings.Join(marks, " ")
	markW := ansi.StringWidth(mark)
	// One cell of margin at the right, as at the left, and one between.
	if mark == "" || l.w-1-markW-1 < 1 {
		return left.truncate(l.w - 1)
	}
	room := l.w - 1 - markW - 1
	return slices.Concat(left.truncate(room).pad(l.w-1-markW), line{{mark, dimStyle}})
}

// keyHints joins the keys that work, as the footer names them: Enter, as
// act names it, and the arrows first, only when act is set, since both act
// on an agent or a title and do nothing with neither drawn.
func keyHints(act string, keys ...string) string {
	if act != "" {
		keys = append([]string{act, "↑↓ move"}, keys...)
	}
	return strings.Join(keys, sep)
}

// searchHints are the keys that work while a query is typed.
func searchHints(act string) string {
	return keyHints(act, "esc clear")
}

// viewHints are the keys that work in a group's view, as hints names them.
func viewHints(btop bool, act string) string {
	if btop {
		return keyHints(act, "b board", "esc back", "m btop", "? help", "q quit")
	}
	return keyHints(act, "b board", "esc back", "? help", "q quit")
}

// hints are the overview's footer keys, with btop when herdr is reachable.
func hints(btop bool, act string) string {
	if btop {
		return keyHints(act, "b board", "m btop", "? help", "q quit")
	}
	return keyHints(act, "b board", "? help", "q quit")
}

// onAgent reports whether f draws an agent for Enter and the arrows to act
// on: one of the open group's, in its view, and else one of any group's.
// With no snapshot, no team here, or a query that matches none, there is
// none.
func onAgent(f Frame, view bool) bool {
	if f.Snapshot == nil {
		return false
	}
	groups := f.Snapshot.Groups
	if view {
		g := groupIndex(groups, f.Group)
		return g >= 0 && len(groups[g].Agents) > 0
	}
	return slices.ContainsFunc(groups, func(g snapshot.Group) bool { return len(g.Agents) > 0 })
}

// staleAfter is the age, in whole seconds, past which the footer says how
// old the drawn snapshot is: v12's 15.
const staleAfter = 15

// dataAge is "data 42s old" when the frame draws a snapshot more than
// staleAfter whole seconds older than its clock. At a minute it switches
// to the same units as the stage ages. It is false
// with no snapshot, with one whose time is after the clock or is the zero
// time, which reports no time at all, and while the snapshot is fresh.
func dataAge(f Frame) (string, bool) {
	if f.Snapshot == nil || f.Snapshot.At.IsZero() {
		return "", false
	}
	secs := int64(f.Now.Sub(f.Snapshot.At) / time.Second)
	if secs <= staleAfter {
		return "", false
	}
	if secs < 60 {
		return "data " + strconv.FormatInt(secs, 10) + "s old", true
	}
	return "data " + Elapsed(&f.Snapshot.At, f.Now) + " old", true
}

// footerParts are the footer's parts, first to last: the search query, the
// data age, the errors, the note, then the key hints, which are the group
// view's when view is set. The footer is cut from the right, so the age
// stays when an error is long.
func footerParts(f Frame, view bool) []seg {
	var parts []seg
	if f.Search {
		// The query leads, so errors never push it off the line.
		parts = append(parts, seg{"/" + clean(f.Query) + "▏", boldStyle})
	}
	if age, ok := dataAge(f); ok {
		parts = append(parts, seg{age, noteStyle})
	}
	for _, err := range f.Errors {
		if err != nil {
			parts = append(parts, seg{"✖ " + clean(err.Error()), errorStyle})
		}
	}
	if f.Note != "" {
		parts = append(parts, seg{clean(f.Note), noteStyle})
	}
	act := ""
	if onAgent(f, view) {
		act = "enter jump"
	}
	if !view && f.Snapshot != nil && onTitle(f.Snapshot.Groups, f.Selection) {
		act = "enter open group"
	}
	switch {
	case f.Board.Open && f.Board.Expanded:
		return append(parts, seg{"↑↓ scroll · pgup/pgdown page · home/end · enter collapse · esc back", dimStyle})
	case f.Board.Open:
		return append(parts, seg{"↑↓ move · enter expand · t team · d daemon · esc back · ? help · q quit", dimStyle})
	case f.Git.Open && f.Snapshot != nil:
		if link := gitLink(f); link != "" {
			parts = append(parts, seg{link, plainStyle})
		}
		return append(parts, seg{"↑↓ move · enter jump · g close · esc back · ? help · q quit", dimStyle})
	case f.Search:
		return append(parts, seg{searchHints(act), dimStyle})
	case view:
		return append(parts, seg{viewHints(f.Btop, act), dimStyle})
	default:
		return append(parts, seg{hints(f.Btop, act), dimStyle})
	}
}

// helpRows are the help overlay's keys and what they do: only keys that
// work, and the btop shortcut only when the opener is available.
func helpRows(btop bool) [][2]string {
	rows := [][2]string{
		{"↑ ↓ / wheel", "move or scroll expanded post"},
		{"pgup/pgdown", "page through expanded post"},
		{"home/end", "start/end of expanded post"},
		{keyEnter, "jump, open group/toggle post"},
		{"click", "jump to agent or open group"},
		{"1-9", "open that group's view"},
		{"esc / ←", "back; esc closes post/help"},
		{"/", "search name/group/item/stage"},
		{"b", "open or close the board"},
		{"t / d", "board team / daemon filter"},
		{"g", "open or close the git view"},
	}
	if btop {
		rows = append(rows, [2]string{"m / click", "btop in a herdr popup"})
	}
	return append(rows, [2]string{"?", "close this help"}, [2]string{"q", "quit"})
}

// glyph is one entry of the help's key: a row's glyph, what it means, and
// its style.
type glyph struct {
	icon, label string
	style       lipgloss.Style
}

func statusGlyph(s snapshot.Status) glyph {
	return glyph{StatusIcon(s), statusLabel(s), statusStyle(s)}
}

// helpLegend is the help overlay's glyph key, two to a row: every status,
// then the plain shell.
var helpLegend = [][]glyph{
	{statusGlyph(snapshot.StatusWorking), statusGlyph(snapshot.StatusIdle)},
	{statusGlyph(snapshot.StatusBlocked), statusGlyph(snapshot.StatusDone)},
	{statusGlyph(snapshot.StatusReady), statusGlyph(snapshot.StatusUnknown)},
	{{shellIcon, shellLabel, statusStyle(snapshot.StatusUnknown)}},
}

// overlayHelp draws the help box centred over the groups: the keys, then
// what each glyph means.
func overlayHelp(canvas []line, l layout, btop bool) {
	const keyCells = 12
	const legendCells = 11
	keys := helpRows(btop)
	rows := make([]line, 0, len(keys)+len(helpLegend))
	for _, r := range keys {
		rows = append(rows, line{
			{" ", plainStyle},
			{r[0] + strings.Repeat(" ", keyCells-ansi.StringWidth(r[0])), boldStyle},
			{r[1] + " ", plainStyle},
		})
	}
	for _, pair := range helpLegend {
		row := line{{" ", plainStyle}}
		for _, g := range pair {
			label := " " + g.label
			row = append(row,
				seg{g.icon, g.style},
				seg{label + strings.Repeat(" ", max(0, legendCells-ansi.StringWidth(label))), plainStyle})
		}
		rows = append(rows, row)
	}
	inner := 0
	for _, r := range rows {
		inner = max(inner, r.width())
	}
	title := line{{" ", accentStyle}, {"help", boldStyle}, {" ", accentStyle}}
	box := make([]line, 0, len(rows)+2)
	box = append(box, slices.Concat(line{{"╭", accentStyle}}, title, line{{strings.Repeat("─", inner-title.width()) + "╮", accentStyle}}))
	for _, r := range rows {
		row := append(line{{"│", accentStyle}}, r.pad(inner)...)
		box = append(box, append(row, seg{"│", accentStyle}))
	}
	box = append(box, line{{"╰" + strings.Repeat("─", inner) + "╯", accentStyle}})

	boxW, boxH := inner+2, len(box)
	x := max(0, (l.w-boxW)/2)
	y := l.top + max(0, (l.avail-boxH)/2)
	if l.avail < boxH {
		y = max(0, (len(canvas)-boxH)/2)
	}
	for i, bl := range box {
		if y+i >= len(canvas) {
			break
		}
		canvas[y+i] = place(canvas[y+i], x, bl.cut(0, l.w-x))
	}
}

// seg is a run of text drawn in one style. Lines are built from segments so
// widths are measured on plain text and styles are applied once, at the end.
type seg struct {
	text  string
	style lipgloss.Style
}

// line is one screen line.
type line []seg

func (l line) width() int {
	n := 0
	for _, s := range l {
		n += ansi.StringWidth(s.text)
	}
	return n
}

func (l line) render(style func(lipgloss.Style) lipgloss.Style) string {
	var b strings.Builder
	for _, s := range l {
		if s.text != "" {
			st := s.style
			if style != nil {
				st = style(st)
			}
			b.WriteString(st.Render(s.text))
		}
	}
	return b.String()
}

// truncate cuts l to at most w cells, ending in "…" when it cut anything.
func (l line) truncate(w int) line {
	if w <= 0 {
		return nil
	}
	if l.width() <= w {
		return l
	}
	room := w - 1 // the ellipsis takes the last cell
	out := make(line, 0, len(l)+1)
	last := plainStyle
	for _, s := range l {
		last = s.style
		sw := ansi.StringWidth(s.text)
		if sw > room {
			if room > 0 {
				out = append(out, seg{ansi.Truncate(s.text, room, ""), s.style})
			}
			break
		}
		out = append(out, s)
		room -= sw
	}
	return append(out, seg{"…", last})
}

// pad extends l with spaces to w cells.
func (l line) pad(w int) line {
	if gap := w - l.width(); gap > 0 {
		return append(l, seg{text: strings.Repeat(" ", gap)})
	}
	return l
}

// cut returns the cells [from, to) of l. A wide character cut at either end
// leaves its cells inside as spaces, in its style, so what is drawn beside
// the cut stays in its column. A zero-width cluster goes with the cell
// before it wherever l's segments break, so a segment that starts at to
// still gives the ones it starts with: of place's two cuts around a box,
// exactly one keeps a zero-width cluster, and only when its cell is outside
// the box.
func (l line) cut(from, to int) line {
	var out line
	col := 0
	for _, s := range l {
		if col > to {
			break
		}
		sw := ansi.StringWidth(s.text)
		if col+sw >= from {
			if text := cutCells(s.text, col, from, to); text != "" {
				out = append(out, seg{text, s.style})
			}
		}
		col += sw
	}
	return out
}

// cutCells returns the cells [from, to) of s, which is text without escape
// sequences that starts at column at: a cluster partly inside is a space
// for each of its cells inside. A zero-width cluster goes with the cell
// before it, and one at the line's start with the line's first cell, as
// ansi.Cut keeps them: after from and up to to, or at the line's start when
// the cut takes the first cell. The columns are the line's, not s's, so
// where the line's segments break changes nothing.
func cutCells(s string, at, from, to int) string {
	var b strings.Builder
	col := at
	for s != "" {
		c, w := ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
		s = s[len(c):]
		if w == 0 {
			if (col > from && col <= to) || (col == 0 && from == 0 && to > 0) {
				b.WriteString(c)
			}
			continue
		}
		if col >= to {
			break
		}
		switch lo, hi := max(col, from), min(col+w, to); {
		case lo == col && hi == col+w:
			b.WriteString(c)
		case lo < hi:
			b.WriteString(strings.Repeat(" ", hi-lo))
		}
		col += w
	}
	return b.String()
}

// place draws over base at column x, padding base with spaces to reach it.
func place(base line, x int, over line) line {
	out := base.cut(0, x).pad(x)
	out = append(out, over...)
	return append(out, base.cut(x+over.width(), math.MaxInt)...)
}

// trimRight drops trailing spaces, except from reverse-video segments,
// whose spaces are visible.
func (l line) trimRight() line {
	out := l
	for len(out) > 0 {
		last := out[len(out)-1]
		if last.style.GetReverse() {
			break
		}
		t := strings.TrimRight(last.text, " ")
		if t != "" {
			out = append(out[:len(out)-1:len(out)-1], seg{t, last.style})
			break
		}
		out = out[:len(out)-1]
	}
	return out
}

// slotsText is a project's test slots as the header and herdr's tab bar
// both show them (A40, A41). A held slot is neither in use nor free: it
// leaves the count, and the text says how many are held.
func slotsText(sl snapshot.Slots) string {
	text := fmt.Sprintf("slots %d/%d", sl.Used, sl.Total-sl.Held)
	if sl.Held > 0 {
		text += fmt.Sprintf(" (%d held)", sl.Held)
	}
	return text
}
